package dashboard

import (
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var expectedModules = []string{

	"static/theme-boot.js",
	"static/app.js",

	"static/views.js",

	"static/recovery.js",
	"static/custom.js",
	"static/state.js",
	"static/util.js",

	"static/viewbar.js",
	"static/ws.js",
	"static/presence.js",
	"static/firstboot.js",
	"static/firstboot-restore.js",
	"static/sandbox.js",
	"static/scripts.js",
	"static/tools.js",

	"static/strings/settings-permissions.js",
	"static/views/settings/permissions.css",
	"static/announce.js",
	"static/dom.js",
	"static/dom-morph.js",
	"static/overlay.js",

	"static/panel.js",
	"static/pending.js",

	"static/pagekey.js",
	"static/say.js",
	"static/shell-auth.js",
	"static/signin.js",
	"static/theme.js",
	"static/interaction-view.js",
	"static/interaction-display.js",

	"static/voice.js",

	"static/voice/playback.js",
	"static/voice/state.js",
	"static/voice/capture.js",
	"static/voice/speech.js",
	"static/voice/session.js",
	"static/voice/modes.js",

	"static/shell/later.js",

	"static/shell/voice-later.js",

	"static/shell/keys.js",
	"static/shell/sheet.js",
	"static/shell/part-failure.js",

	"static/voice-stream.js",
	"static/voice-echo.js",

	"static/voice-capture.worklet.js",

	"static/sections.js",
	"static/sections-frames.js",
	"static/bridge.js",
	"static/section-api.js",

	"static/shell/project-pill.js",
	"static/shell/router.js",
	"static/registry.js",
	"static/components/button/button.js",
	"static/components/chip/chip.js",
	"static/components/os-note/os-note.js",
	"static/components/tabs/tabs.js",
	"static/components/top-bar/top-bar.js",
	"static/components/model-switch/model-switch.js",
	"static/shell/reload-keep.js",
	"static/shell/keep.js",
	"static/shell/visit.js",
	"static/components/side-nav/side-nav.js",

	"static/views/firstrun/start.js",
	"static/strings/firstrun.js",
	"static/strings/shell.js",
	"static/strings/identity.js",
	"static/views/chat.js",

	"static/views/chat/thread.js",
	"static/views/chat/draft.js",
	"static/views/chat/draft.css",
	"static/views/chat/dom.js",
	"static/views/chat/asks.js",
	"static/views/chat/sends.js",
	"static/views/chat/long-text.js",
	"static/views/chat/receipts.js",
	"static/views/chat/receipt-spend.js",
	"static/views/chat/thinking.js",
	"static/views/chat/reply.js",
	"static/components/ask/ask.js",
	"static/components/reply-box/reply-box.js",

	"static/views/home/note.js",
	"static/views/home/note-page.js",
	"static/components/note/note.js",
	"static/shell/thread-place.js",
	"static/strings/home.js",

	"static/transport/channel.js",

	"static/views/identity/beliefs.js",
	"static/views/identity/trail.js",
	"static/views/chat/why.js",
	"static/components/belief-row/belief-row.js",
	"static/components/why-trail/why-trail.js",

	"static/views/identity/beliefs-show.js",
	"static/strings/beliefs-show.js",

	"static/views/identity/who.js",
	"static/views/identity/between.js",
	"static/views/identity/experiences.js",
	"static/views/identity/record.js",
	"static/components/in-words/in-words.js",
	"static/views/identity/relationships.js",
	"static/views/identity/page.js",
	"static/views/identity/record-read.js",
	"static/views/identity/when.js",
	"static/components/mark/look.js",
	"static/components/mark/mark.js",
	"static/shell/mark-place.js",
	"static/shell/menu.js",
	"static/components/outcome-row/outcome-row.js",
	"static/strings/chat.js",
	"static/strings/chat-draft.js",
	"static/strings/receipt-spend.js",

	"static/shell/page-note.js",
	"static/strings/status.js",

	"static/views/settings/status.js",

	"static/views/settings/app.js",
	"static/views/settings/app.css",
	"static/strings/settings-app.js",
	"static/strings/settings-voice.js",
	"static/views/settings/voice.css",
	"static/views/settings/access.css",
	"static/strings/settings-access.js",
	"static/strings/settings-phone.js",
	"static/views/settings/people.css",
	"static/views/settings/people-say.js",
	"static/strings/settings-people.js",

	"static/strings/settings-model.js",

	"static/views/settings/technical/technical.js",
	"static/views/settings/technical/sent.js",
	"static/views/settings/technical/logs.js",
	"static/strings/settings-technical.js",
	"static/strings/components.js",
	"static/views/attach.js",
	"static/views/model-picker.js",
	"static/views/home.js",
	"static/views/work.js",

	"static/views/work-recorded.js",

	"static/waiting.js",
	"static/views/projects.js",
	"static/views/projects.css",

	"static/strings/projects.js",

	"static/views/delivered.js",
	"static/views/memory.js",
	"static/views/identity.js",
	"static/views/plugins.js",

	"static/views/plugins/catalog.js",
	"static/views/plugins/card.js",
	"static/views/plugins/stored.js",
	"static/views/plugins/accounts.js",
	"static/views/settings.js",

	"static/views/settings/parts.js",
	"static/views/settings/state.js",
	"static/views/settings/save.js",
	"static/views/settings/applies.js",
	"static/views/settings/modelwords.js",

	"static/views/settings/keep.js",
	"static/views/settings/access.js",
	"static/views/settings/access-routes.js",
	"static/views/settings/phone.js",
	"static/views/settings/people.js",
	"static/views/settings/permissions.js",
	"static/views/settings/model.js",

	"static/views/settings/local.js",
	"static/views/settings/local-rule.js",
	"static/strings/settings-local.js",
	"static/views/settings/capabilities.js",
	"static/views/settings/voice.js",
	"static/views/settings/voice-speakers.js",
	"static/views/settings/technical/forms.js",
	"static/views/settings/technical/record-state.js",
	"static/views/settings/technical/savebar.js",
	"static/views/settings/technical/reflection.js",
	"static/views/settings/technical/limits.js",
	"static/views/settings/technical/setting-names.js",
	"static/views/settings/technical/in-force.js",
	"static/views/settings/technical/layout.js",
	"static/views/settings/pass-now.js",
	"static/views/settings/limit-row.css",
	"static/strings/settings-technical-forms.js",
	"static/views/plugin-setting.js",

	"static/views/backups.js",
	"static/views/backups.css",
	"static/strings/settings-backups.js",
	"static/views/mail-repair.js",
	"static/views/messages.js",
	"static/views/expert.js",
	"static/views/record.js",
}

var moduleRef = regexp.MustCompile(`(?m)(?:^\s*(?:import|export)\s[^;]*?\sfrom\s*'([^']+)'|^\s*import\s*'([^']+)'|\bimport\(\s*'([^']+)'\s*\)|new URL\(\s*'([^']+)'\s*,\s*import\.meta\.url\))`)

func TestExpectedModulesCoverEveryModuleTheShellLoads(t *testing.T) {
	listed := map[string]bool{}
	for _, m := range expectedModules {
		listed[m] = true
	}
	idx, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	var queue []string
	for _, m := range regexp.MustCompile(`<script[^>]*\ssrc="\./([^"]+\.js)"`).FindAllSubmatch(idx, -1) {
		queue = append(queue, "static/"+string(m[1]))
	}
	if len(queue) == 0 {
		t.Fatal("index.html loads no module")
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		if !listed[p] {
			t.Errorf("%s is loaded by the shell but not listed in expectedModules", p)
		}
		src, err := staticFS.ReadFile(p)
		if err != nil {
			t.Errorf("%s is loaded by the shell and is not embedded: %v", p, err)
			continue
		}
		for _, m := range moduleRef.FindAllSubmatch(src, -1) {
			ref := string(m[1]) + string(m[2]) + string(m[3])
			if !strings.HasPrefix(ref, "./") && !strings.HasPrefix(ref, "../") {
				ref = ""
			}

			if u := string(m[4]); u != "" && !strings.Contains(u, ":") && !strings.HasPrefix(u, "/") {
				ref = u
			}
			if ref == "" {
				continue
			}
			queue = append(queue, path.Join(path.Dir(p), ref))
		}
	}
	if len(seen) < 30 {
		t.Fatalf("the walk reached %d modules — the reference pattern no longer matches the frame's imports", len(seen))
	}
	for _, want := range []string{
		"static/shell/menu.js",
		"static/views/identity/beliefs-show.js",
		"static/strings/beliefs-show.js",
	} {
		if !seen[want] {
			t.Errorf("%s was not reached by moduleRef from static/index.html — keep the initial dynamic import literal so the walker can follow its dependencies", want)
		}
	}
}

func TestEmbeddedJSSyntax(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available — JS syntax check skipped")
	}

	found := map[string]bool{}
	total := 0
	tmp := t.TempDir()
	err = fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".js") {
			return nil
		}
		raw, rerr := staticFS.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read embedded %s: %v", p, rerr)
		}
		if len(raw) == 0 {
			t.Fatalf("%s is EMPTY — the embed carried a hollow module", p)
		}
		found[p] = true
		total += len(raw)

		flat := strings.ReplaceAll(strings.TrimPrefix(p, "static/"), "/", "__") + ".mjs"
		fpath := filepath.Join(tmp, flat)
		if werr := os.WriteFile(fpath, raw, 0600); werr != nil {
			t.Fatal(werr)
		}
		if out, cerr := exec.Command(node, "--check", fpath).CombinedOutput(); cerr != nil {
			t.Errorf("%s has a SYNTAX ERROR — the UI is dead on load:\n%s", p, out)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, m := range expectedModules {

		if !strings.HasSuffix(m, ".js") {
			if _, err := staticFS.ReadFile(m); err != nil {
				t.Errorf("expected file %s is not embedded — a view would load unstyled", m)
			}
			continue
		}
		if !found[m] {
			t.Errorf("expected module %s is not embedded — a view would load blank", m)
		}
	}
	if total < 10000 {
		t.Fatalf("all modules together are %d bytes — suspiciously small, extraction broken?", total)
	}

	idx, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	shell := string(idx)
	if strings.Contains(shell, "<script>") {
		t.Error("index.html has an inline <script> — UP1 forbids unchecked inline JS; put it in a module")
	}
	entry := strings.Index(shell, `<script type="module" src="./app.js"></script>`)
	if entry < 0 {
		t.Error("index.html does not load ./app.js as the module entry — the UI cannot boot")
	}

	way := strings.Index(shell, `<script type="module" src="./recovery.js"></script>`)
	last := strings.Index(shell, `<script type="module" src="./custom.js"></script>`)
	if way < 0 || way < entry || last < way {
		t.Errorf("index.html must load ./app.js, then ./recovery.js, then ./custom.js (at %d, %d, %d)", entry, way, last)
	}

	way2, err := staticFS.ReadFile("static/recovery.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(way2), "import('./app.js')") || regexp.MustCompile(`(?m)^\s*import\s`).Match(way2) {
		t.Error("recovery.js must ask for ./app.js by a dynamic import and import nothing statically — a module it cannot load would take the way out with it")
	}
}

func TestTheErrorDispatchDisarmsEveryProjectSaveSlot(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("static", "ws.js"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	var line string
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, "rejectCreate(requestID)") {
			line = l
			break
		}
	}
	if line == "" {
		t.Fatal("could not find the correlated-error dispatch line in ws.js")
	}
	for _, want := range []string{"rejectCreate", "rejectFocusSave", "rejectContractSave"} {
		if !strings.Contains(line, want+"(requestID)") {
			t.Errorf("the error dispatch does not disarm %s — a refused save leaves its slot armed and the button inert until reload:\n\t%s", want, strings.TrimSpace(line))
		}
	}

	for _, want := range []string{"rejectFocusSave", "rejectContractSave"} {
		if !strings.Contains(text, want+",") && !strings.Contains(text, want+" }") {
			t.Errorf("%s is called but not imported in ws.js", want)
		}
	}
}
