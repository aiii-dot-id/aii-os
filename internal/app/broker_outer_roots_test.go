package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

type doorRoute struct {
	name  string
	hands func(t *testing.T, r outerRig, path string) bool
}

var externalRoutes = []doorRoute{
	{"the plugin door, by path", func(t *testing.T, r outerRig, path string) bool {
		_, _, err := r.wiredPluginDoor().Look().Admit("plugin fs.read", path)
		return err == nil
	}},
	{"the plugin door, through its handle", func(t *testing.T, r outerRig, path string) bool {
		gate := r.wiredPluginDoor().Look()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		return gate.Held(info, f) == nil
	}},
	{"the show door's question", func(t *testing.T, r outerRig, path string) bool {
		_, _, ok := r.a.admitShownFile(path)
		return ok
	}},
	{"the show door's open for a model", func(t *testing.T, r outerRig, path string) bool {
		return r.opens(path)
	}},
	{"the page", func(t *testing.T, r outerRig, path string) bool {
		return r.pageServes(t, path)
	}},
}

const controlBound = 10 * time.Second

func within(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(controlBound):
		t.Fatalf("%s did not happen within %v", what, controlBound)
	}
}

func releasing(t *testing.T) (release <-chan struct{}, let func()) {
	ch := make(chan struct{})
	var once sync.Once
	let = func() { once.Do(func() { close(ch) }) }
	t.Cleanup(let)
	return ch, let
}

func (r outerRig) pageServes(t *testing.T, path string) bool {
	t.Helper()
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("rig: the bytes the page should hand over: %v", err)
	}
	h := &dashboard.WSHandler{}
	r.a.wireProjectHooks(h)
	s := dashboard.New("127.0.0.1", 0, h)
	if _, err := s.Start(""); err != nil {
		t.Fatalf("rig: a page's dashboard: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		s.Shutdown(ctx)
	}()
	client := &http.Client{Timeout: controlBound}
	res, err := client.Get("http://" + s.BoundAddr() + "/w?p=" + url.QueryEscape(path))
	if err != nil {
		t.Errorf("the page did not answer for %s: %v", path, err)
		return false
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Errorf("the page's answer for %s could not be read: %v", path, err)
		return false
	}
	switch res.StatusCode {
	case http.StatusOK:
		if !bytes.Equal(body, want) {
			t.Errorf("the page answered 200 for %s with %d bytes that are not the %d the file held when it was asked: %q", path, len(body), len(want), body)
		}
		return true
	case http.StatusNotFound:
		if strings.Contains(string(body), "inert fixture") {
			t.Errorf("the page's refusal of %s carries the credential's bytes", path)
		}
		return false
	}
	t.Errorf("the page answered %d for %s, want 200 with the file or the route's 404: %q", res.StatusCode, path, body)
	return true
}

func sandboxOnWithACredentialPicture(t *testing.T) (r outerRig, picture, folder string) {
	t.Helper()
	r = newOuterRig(t)
	if err := r.a.setSandboxOff(false, true); err != nil {
		t.Fatalf("rig: sandbox on: %v", err)
	}
	picture = filepath.Join(filepath.Dir(r.notes), "borrowed.png")
	if err := os.Link(r.alias, picture); err != nil {
		t.Fatalf("rig: a second name in the home of the borrowed credential: %v", err)
	}
	return r, picture, filepath.Dir(r.outside)
}

func TestAGrantOrARevocationHoldsAtTheExternalDoorsAtOnce(t *testing.T) {
	for _, route := range externalRoutes {
		t.Run(route.name, func(t *testing.T) {
			r, picture, folder := sandboxOnWithACredentialPicture(t)
			if err := r.a.changeSandboxRoot(folder, true); err != nil {
				t.Fatalf("grant %s: %v", folder, err)
			}
			if !route.hands(t, r, picture) {
				t.Errorf("AFTER THE GRANT of the folder that holds it, %s still refuses the second name of the borrowed credential", route.name)
			}

			r.a.applySubstrate(r.a.configSnapshot)
			if err := r.a.changeSandboxRoot(folder, false); err != nil {
				t.Fatalf("revoke %s: %v", folder, err)
			}
			if route.hands(t, r, picture) {
				t.Errorf("AFTER THE REVOCATION of the folder that holds it, %s still hands out the second name of the borrowed credential", route.name)
			}
		})
	}
}

func TestWhileSafeHoldsTheExternalDoorsKeepWhatASuspendedGrantHeldOpen(t *testing.T) {
	for _, route := range externalRoutes {
		t.Run(route.name, func(t *testing.T) {
			r, picture, folder := sandboxOnWithACredentialPicture(t)
			r.a.toolReg.SetHoldSource(r.a.Hold)
			if err := r.a.changeSandboxRoot(folder, true); err != nil {
				t.Fatalf("grant %s: %v", folder, err)
			}
			r.a.applySubstrate(r.a.configSnapshot)
			if !route.hands(t, r, picture) {
				t.Fatalf("rig: with the folder granted and named, %s refuses the second name of the borrowed credential", route.name)
			}
			r.a.enterSafe("test: the record did not verify")
			if in := r.a.toolReg.RootsInForce(); len(in) != 0 {
				t.Fatalf("rig: while SAFE holds the roots in force are first boot's, none: %v", in)
			}
			if route.hands(t, r, picture) {
				t.Errorf("WHILE SAFE HOLDS %s hands out the second name of a credential whose folder's grant SAFE closed", route.name)
			}
		})
	}
}

func TestAReloadThatChangesTheRootsHoldsAtTheExternalDoorsAtOnce(t *testing.T) {
	for _, route := range externalRoutes {
		t.Run(route.name, func(t *testing.T) {
			r, picture, folder := sandboxOnWithACredentialPicture(t)
			cfg := r.a.configSnapshot()
			cfg.Tools.ExtraRoots = []string{folder}
			if _, err := saveConfig(&cfg); err != nil {
				t.Fatal(err)
			}
			r.a.live.Store(true)
			r.a.reloadConfig()
			if _, held := r.a.toolReg.Roots(); len(held) != 1 {
				t.Fatalf("rig: the reload did not set the hand-edited root: %v", held)
			}
			if !route.hands(t, r, picture) {
				t.Errorf("AFTER A RELOAD granted the folder that holds it, %s still refuses the second name of the borrowed credential", route.name)
			}
		})
	}
}

func TestTheShowDoorHandsOutTheFileItAdmittedNotOneSwappedIn(t *testing.T) {
	for _, route := range externalRoutes {
		if route.name != "the show door's open for a model" && route.name != "the page" {
			continue
		}
		t.Run(route.name, func(t *testing.T) {
			r, _, _ := sandboxOnWithACredentialPicture(t)
			swapped := filepath.Join(filepath.Dir(r.notes), "swapped.png")
			if err := os.WriteFile(swapped, []byte("an ordinary picture of the home"), 0o600); err != nil {
				t.Fatal(err)
			}
			if !route.hands(t, r, swapped) {
				t.Fatalf("rig: %s does not hand out an ordinary picture of the home", route.name)
			}
			prev := shownStep
			t.Cleanup(func() { shownStep = prev })
			shownStep = func(step string) {
				if step != "admitted" {
					return
				}
				shownStep = prev
				if err := os.Remove(swapped); err != nil {
					t.Error(err)
					return
				}
				if err := os.Link(r.alias, swapped); err != nil {
					t.Error(err)
				}
			}
			if route.hands(t, r, swapped) {
				t.Errorf("%s admitted a path as an ordinary picture and handed out the credential put there after it was admitted", route.name)
			}
			if _, _, ok := r.a.admitShownFile(swapped); ok {
				t.Error("rig: the credential now at the path is admitted by its name")
			}
		})
	}
}

func TestRequestsThatArriveTogetherShareANamingAndTheFirstAfterTheSourceIsBackRecovers(t *testing.T) {
	r := newOuterRig(t)
	table, err := os.ReadFile(r.provPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.provPath); err != nil {
		t.Fatal(err)
	}
	r.a.applySubstrate(r.a.configSnapshot)
	const requests = 5
	var namings, arrivals atomic.Int32
	allArrived, begun := make(chan struct{}), make(chan struct{})
	var holding atomic.Bool
	prev := substrateStep
	t.Cleanup(func() { substrateStep = prev })
	release, let := releasing(t)
	substrateStep = func(step string) {
		switch step {
		case "arrived":
			if arrivals.Add(1) == requests {
				close(allArrived)
			}
		case "named":
			namings.Add(1)
			if holding.CompareAndSwap(false, true) {
				close(begun)
				<-release
			}
		}
	}
	var wg sync.WaitGroup
	shown := make(chan bool, requests)
	ask := func() {
		defer wg.Done()
		shown <- r.opens(r.notes)
	}
	wg.Add(1)
	go ask()
	within(t, begun, "the first request's naming")
	for range requests - 1 {
		wg.Add(1)
		go ask()
	}
	select {
	case <-allArrived:
	case <-time.After(controlBound):
		t.Errorf("only %d of %d requests arrived at the door's naming while the first naming was held", arrivals.Load(), requests)
	}
	let()
	answered := make(chan struct{})
	go func() { wg.Wait(); close(answered) }()
	within(t, answered, "every request's answer")
	close(shown)
	for ok := range shown {
		if ok {
			t.Error("with the provider table gone the show door handed out an ordinary file")
		}
	}
	if got := namings.Load(); got != 2 {
		t.Errorf("%d requests arriving together while the provider table is gone named the places %d times, want 2: the first request's naming, and one more for the four that arrived while it was on its way", requests, got)
	}
	if err := os.WriteFile(r.provPath, table, 0o600); err != nil {
		t.Fatal(err)
	}
	if !r.opens(r.notes) {
		t.Error("the first request after the provider table came back does not hand out an ordinary file of the home")
	}
	if got := namings.Load(); got != 3 {
		t.Errorf("the first request after the provider table came back named %d times, want once", got-2)
	}
}

func TestAFailedNamingBegunBeforeTheSourceCameBackAnswersNoRequestAfterIt(t *testing.T) {
	r := newOuterRig(t)
	table, err := os.ReadFile(r.provPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.provPath); err != nil {
		t.Fatal(err)
	}
	r.a.applySubstrate(r.a.configSnapshot)
	held, arrived, moved := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var holding, waiting atomic.Bool
	prev := substrateStep
	t.Cleanup(func() { substrateStep = prev })
	release, let := releasing(t)
	substrateStep = func(step string) {
		switch {
		case step == "named" && holding.CompareAndSwap(false, true):
			close(held)
			<-release
		case step == "arrived" && waiting.CompareAndSwap(false, true):
			close(arrived)
			<-moved
		}
	}
	go func() {
		defer close(moved)
		if err := r.a.setSandboxOff(false, true); err != nil {
			t.Errorf("rig: sandbox on: %v", err)
		}
	}()
	within(t, held, "the move's naming")
	if err := os.WriteFile(r.provPath, table, 0o600); err != nil {
		t.Fatal(err)
	}
	shown := make(chan bool, 1)
	go func() { shown <- r.opens(r.notes) }()
	select {
	case <-arrived:
	case <-time.After(controlBound):
		t.Error("the request never arrived at the door's naming")
	}
	let()
	select {
	case ok := <-shown:
		if !ok {
			t.Error("the first request after the provider table came back was answered by a failed naming that began before it, and refused an ordinary file of the home")
		}
	case <-time.After(controlBound):
		t.Error("the request after the provider table came back had no answer")
	}
}

func (r outerRig) wiredPluginDoor() pluginSandbox {
	return newPluginSandbox(r.a.toolReg, r.a.configSnapshot()).renaming(r.a.renameIfStale)
}

func (r outerRig) opens(path string) bool {
	f, _, _, _ := r.a.openShown(path)
	if f != nil {
		f.Close()
	}
	return f != nil
}
