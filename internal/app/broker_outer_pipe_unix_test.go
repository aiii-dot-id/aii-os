//go:build unix

package app

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestAPipePutAtAShownPathInPlaceOfAFileHoldsNoRoute(t *testing.T) {
	for _, route := range externalRoutes {
		if route.name != "the show door's open for a model" && route.name != "the page" {
			continue
		}
		t.Run(route.name, func(t *testing.T) {
			r, _, _ := sandboxOnWithACredentialPicture(t)
			changing := filepath.Join(filepath.Dir(r.notes), "changing.png")
			if err := os.WriteFile(changing, []byte("an ordinary picture of the home"), 0o600); err != nil {
				t.Fatal(err)
			}
			if !route.hands(t, r, changing) {
				t.Fatalf("rig: %s does not hand out an ordinary picture of the home", route.name)
			}
			prev := shownStep
			t.Cleanup(func() { shownStep = prev })
			shownStep = func(step string) {
				if step != "admitted" {
					return
				}
				shownStep = prev
				if err := os.Remove(changing); err != nil {
					t.Error(err)
					return
				}
				if err := syscall.Mkfifo(changing, 0o600); err != nil {
					t.Errorf("rig: a pipe at the admitted path: %v", err)
				}
			}

			t.Cleanup(func() {
				if w, err := os.OpenFile(changing, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
					w.Close()
				}
			})
			answered := make(chan bool, 1)
			go func() { answered <- route.hands(t, r, changing) }()
			select {
			case handed := <-answered:
				if handed {
					t.Errorf("%s handed out a pipe put at the path after it was admitted", route.name)
				}
			case <-time.After(controlBound):
				t.Errorf("%s waited on a pipe put at the path after it was admitted, past %v", route.name, controlBound)
			}
		})
	}
}
