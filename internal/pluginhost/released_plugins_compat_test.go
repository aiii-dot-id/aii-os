package pluginhost

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

type releasedPluginMember struct {
	kind         string
	interfaceID  string
	interfaceVer int
	relPath      string
	sourcePath   string
	sha256       string
}

type releasedPluginCorpus struct {
	id             string
	packageSHA256  string
	repo           string
	tag            string
	commit         string
	interfaces     []packagefmt.InterfaceDecl
	interfaceSeen  map[string]bool
	descriptorRels []string
	members        map[string]releasedPluginMember
	explicitNone   bool
}

func parseReleasedPluginsManifest(raw []byte) (map[string]*releasedPluginCorpus, map[string]string, error) {
	plugins := make(map[string]*releasedPluginCorpus)
	byPkgSHA := make(map[string]string)
	expectedDisk := make(map[string]string)

	for idx, rawLine := range strings.Split(strings.TrimRight(string(raw), "\r\n"), "\n") {
		lineno := idx + 1
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 11 {
			return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: expected 11 tab-separated columns, got %d", lineno, len(cols))
		}
		pid, pkgSHA, repo, tag, commit, ifaceID, ifaceVerStr, kind, rel, srcPath, sum :=
			cols[0], cols[1], cols[2], cols[3], cols[4], cols[5], cols[6], cols[7], cols[8], cols[9], cols[10]
		if pid == "" || repo == "" || tag == "" || ifaceID == "" {
			return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: empty metadata column", lineno)
		}
		if len(pkgSHA) != 64 || !isLowerHex(pkgSHA) {
			return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: invalid package_sha256 %q", lineno, pkgSHA)
		}
		if len(commit) != 40 || !isLowerHex(commit) {
			return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: invalid commit %q", lineno, commit)
		}
		ifaceVer, err := strconv.Atoi(ifaceVerStr)
		if err != nil || ifaceVer <= 0 {
			return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: invalid interface_ver %q", lineno, ifaceVerStr)
		}
		if prevPID, dup := byPkgSHA[pkgSHA]; dup && prevPID != pid {
			return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: duplicate package_sha256 %s across %s and %s", lineno, pkgSHA, prevPID, pid)
		}
		byPkgSHA[pkgSHA] = pid
		p, ok := plugins[pid]
		if !ok {
			p = &releasedPluginCorpus{
				id:            pid,
				packageSHA256: pkgSHA,
				repo:          repo,
				tag:           tag,
				commit:        commit,
				interfaceSeen: make(map[string]bool),
				members:       make(map[string]releasedPluginMember),
			}
			plugins[pid] = p
		} else if p.packageSHA256 != pkgSHA || p.repo != repo || p.tag != tag || p.commit != commit {
			return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: conflicting metadata for plugin %s", lineno, pid)
		}
		ifaceKey := fmt.Sprintf("%s@v%d", ifaceID, ifaceVer)
		switch kind {
		case "none":
			if rel != "-" || srcPath != "-" || sum != "-" {
				return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: kind=none must use '-' for rel/source/sha256", lineno)
			}
			if p.explicitNone {
				return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: duplicate kind=none for %s", lineno, pid)
			}
			p.explicitNone = true
		case "descriptor", "schema":
			if !isSafeRelPath(rel) || len(sum) != 64 || !isLowerHex(sum) {
				return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: invalid rel_path %q or sha256 %q", lineno, rel, sum)
			}
			if _, dup := p.members[rel]; dup {
				return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: duplicate member %s for %s", lineno, rel, pid)
			}
			if kind == "descriptor" {
				decl := packagefmt.InterfaceDecl{ID: ifaceID, Version: ifaceVer}
				wantDesc := descriptorFile(decl)
				if rel != wantDesc {
					return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: descriptor path %q != %q", lineno, rel, wantDesc)
				}
				if p.interfaceSeen[ifaceKey] {
					return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: duplicate descriptor for %s interface %s", lineno, pid, ifaceKey)
				}
				p.interfaceSeen[ifaceKey] = true
				p.interfaces = append(p.interfaces, decl)
				p.descriptorRels = append(p.descriptorRels, rel)
			}
			p.members[rel] = releasedPluginMember{
				kind:         kind,
				interfaceID:  ifaceID,
				interfaceVer: ifaceVer,
				relPath:      rel,
				sourcePath:   srcPath,
				sha256:       sum,
			}
			diskRel := pid + "/" + rel
			expectedDisk[diskRel] = sum
		default:
			return nil, nil, fmt.Errorf("MANIFEST.tsv:%d: unknown member_kind %q", lineno, kind)
		}
	}

	if len(plugins) == 0 {
		return nil, nil, fmt.Errorf("MANIFEST.tsv declared zero plugins")
	}
	for pid, p := range plugins {
		for rel, mem := range p.members {
			if mem.kind == "schema" {
				ifaceKey := fmt.Sprintf("%s@v%d", mem.interfaceID, mem.interfaceVer)
				if !p.interfaceSeen[ifaceKey] {
					return nil, nil, fmt.Errorf("MANIFEST.tsv: schema %s for %s names undeclared interface %s", rel, pid, ifaceKey)
				}
			}
		}
	}
	return plugins, expectedDisk, nil
}

func loadReleasedPluginsCorpus(t *testing.T, root string) map[string]*releasedPluginCorpus {
	t.Helper()
	manifestPath := filepath.Join(root, "MANIFEST.tsv")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read %s: %v", manifestPath, err)
	}
	plugins, expectedDisk, err := parseReleasedPluginsManifest(raw)
	if err != nil {
		t.Fatal(err)
	}

	seenDisk := make(map[string]bool, len(expectedDisk))
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		relOS, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(relOS)
		if relSlash == "MANIFEST.tsv" {
			return nil
		}
		wantSum, ok := expectedDisk[relSlash]
		if !ok {
			return fmt.Errorf("unlisted file in corpus: %s", relSlash)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		got := sha256.Sum256(b)
		if hex.EncodeToString(got[:]) != wantSum {
			return fmt.Errorf("digest mismatch for %s: got %x, want %s", relSlash, got, wantSum)
		}
		seenDisk[relSlash] = true
		return nil
	}); err != nil {
		t.Fatalf("corpus disk verification failed: %v", err)
	}
	for relSlash := range expectedDisk {
		if !seenDisk[relSlash] {
			t.Fatalf("MANIFEST.tsv member missing on disk: %s", relSlash)
		}
	}
	return plugins
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}

func isSafeRelPath(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func loadCorpusPackageInputs(root string, p *releasedPluginCorpus) (*packagefmt.Manifest, *packagefmt.Result, map[string][]byte, error) {
	m := &packagefmt.Manifest{
		ID:      p.id,
		Version: strings.TrimPrefix(p.tag, "v"),
	}
	m.Interfaces = &packagefmt.InterfaceSet{
		Core: append([]packagefmt.InterfaceDecl(nil), p.interfaces...),
	}
	digests := make(map[string]string, len(p.members))
	held := make(map[string][]byte, len(p.members))
	for rel, mem := range p.members {
		b, err := os.ReadFile(filepath.Join(root, p.id, filepath.FromSlash(rel)))
		if err != nil {
			return nil, nil, nil, err
		}
		digests[rel] = "sha256:" + mem.sha256
		held[rel] = b
	}
	res := &packagefmt.Result{
		Manifest:    m,
		FileDigests: digests,
	}
	return m, res, held, nil
}

func verifyReleasedPluginAdmission(p *releasedPluginCorpus, m *packagefmt.Manifest, res *packagefmt.Result, held map[string][]byte, schemaBound int) (*descriptorSet, error) {
	if len(p.descriptorRels) == 0 {
		return nil, fmt.Errorf("%s: missing descriptor row", p.id)
	}
	set, err := loadDescriptors("", res, held, m, schemaBound)
	if err != nil {
		return nil, err
	}
	declaredByIface := make(map[string]map[string]bool)
	for _, drel := range p.descriptorRels {
		dmem := p.members[drel]
		ifaceKey := fmt.Sprintf("%s@v%d", dmem.interfaceID, dmem.interfaceVer)
		descBytes, ok := set.files[drel]
		if !ok {
			return nil, fmt.Errorf("%s: descriptor %s was not loaded", p.id, drel)
		}
		var ops []struct {
			ID     string `json:"id"`
			Input  string `json:"input"`
			Output string `json:"output"`
		}
		if err := json.Unmarshal(descBytes, &ops); err != nil {
			return nil, fmt.Errorf("%s: parse descriptor %s: %w", p.id, drel, err)
		}
		addRef := func(rel string) {
			if declaredByIface[rel] == nil {
				declaredByIface[rel] = make(map[string]bool)
			}
			declaredByIface[rel][ifaceKey] = true
		}
		for _, op := range ops {
			od, ok := set.ops[op.ID]
			if !ok {
				return nil, fmt.Errorf("%s: operation %q missing from loaded descriptorSet", p.id, op.ID)
			}
			if op.Input != "" {
				addRef(op.Input)
				if od.input == nil || od.raw == nil {
					return nil, fmt.Errorf("%s: operation %q input schema %s was not compiled", p.id, op.ID, op.Input)
				}
			}
			if op.Output != "" {
				addRef(op.Output)
				if od.output == nil || od.outputRaw == nil {
					return nil, fmt.Errorf("%s: operation %q output schema %s was not compiled", p.id, op.ID, op.Output)
				}
			}
		}
	}

	listedSchemas := make(map[string]releasedPluginMember)
	for rel, mem := range p.members {
		if mem.kind == "schema" {
			listedSchemas[rel] = mem
		}
	}
	if p.explicitNone {
		if len(listedSchemas) != 0 || len(declaredByIface) != 0 {
			return nil, fmt.Errorf("%s: marked kind=none but listed=%d declared=%d schemas", p.id, len(listedSchemas), len(declaredByIface))
		}
		return set, nil
	}
	if len(listedSchemas) == 0 {
		return nil, fmt.Errorf("%s: no schema rows and no explicit kind=none record", p.id)
	}
	for rel := range declaredByIface {
		if _, ok := listedSchemas[rel]; !ok {
			return nil, fmt.Errorf("%s: descriptor declares %s which is missing from corpus inventory", p.id, rel)
		}
	}
	for rel, mem := range listedSchemas {
		owners := declaredByIface[rel]
		if len(owners) == 0 {
			return nil, fmt.Errorf("%s: corpus lists unreferenced schema %s not declared by descriptors %v", p.id, rel, p.descriptorRels)
		}
		rowIface := fmt.Sprintf("%s@v%d", mem.interfaceID, mem.interfaceVer)
		if !owners[rowIface] {
			refs := make([]string, 0, len(owners))
			for k := range owners {
				refs = append(refs, k)
			}
			sort.Strings(refs)
			return nil, fmt.Errorf("%s: schema %s attributed to interface %s, which does not reference it (referenced by %v)", p.id, rel, rowIface, refs)
		}
	}
	return set, nil
}

func TestReleasedFirstPartyPluginSchemasAdmittedByHost(t *testing.T) {
	root := filepath.Join("testdata", "released_plugins")
	plugins := loadReleasedPluginsCorpus(t, root)

	requiredPackages := map[string]string{
		"d73ffe5372cbc02e4b2c3cd32991ff4e38b70974e9c0f7bb3c9381cb219d9ccd": "id.aiii.memory",
		"a58e9d5604f5c67f8ff1efe95a01746d26cc57814ac8cf3a88d0c89657bf6a2f": "id.aiii.planning",
		"2df951df9bf27f9b4bf28b7057a1ce28c409fb468e4dd33aa317c51592168345": "id.aiii.codequality",
		"e75aeda9002ee6a4f317162ee430bfa8182f5af8703ace4101480c0164ee91cf": "id.aiii.jev",
		"6dd36476e3cf2f2dbcd51f2f4181fdaecd9cdf47be32831a9f85b1c1fd832d9c": "id.aiii.meaning",
		"efe8d3fc7201fc2803e61ff90393eae7fb7d4bb9b333af664e9c00fcf8809868": "id.aiii.voice",
	}
	byPkgSHA := make(map[string]*releasedPluginCorpus, len(plugins))
	for _, p := range plugins {
		byPkgSHA[p.packageSHA256] = p
	}
	if len(plugins) != len(requiredPackages) {
		t.Fatalf("MANIFEST.tsv declared %d packages, want %d pinned released packages", len(plugins), len(requiredPackages))
	}
	for pkgSHA, wantSlot := range requiredPackages {
		p, ok := byPkgSHA[pkgSHA]
		if !ok {
			t.Fatalf("required released package_sha256 %s (%s) missing from MANIFEST.tsv", pkgSHA, wantSlot)
		}
		if p.id != wantSlot {
			t.Fatalf("released package_sha256 %s bound to corpus slot %q, want %q", pkgSHA, p.id, wantSlot)
		}
	}

	pids := make([]string, 0, len(plugins))
	for pid := range plugins {
		pids = append(pids, pid)
	}
	sort.Strings(pids)

	for _, pid := range pids {
		p := plugins[pid]
		t.Run("admit/"+pid+"@"+p.tag, func(t *testing.T) {
			m, res, held, err := loadCorpusPackageInputs(root, p)
			if err != nil {
				t.Fatalf("load corpus inputs: %v", err)
			}
			if _, err := verifyReleasedPluginAdmission(p, m, res, held, 0); err != nil {
				t.Fatalf("host refused released first-party package %s@%s: %v", p.id, p.tag, err)
			}
		})
	}

	voice := plugins["id.aiii.voice"]
	if len(voice.interfaces) != 4 || len(voice.descriptorRels) != 4 {
		t.Fatalf("id.aiii.voice declared %d interfaces / %d descriptors, want 4", len(voice.interfaces), len(voice.descriptorRels))
	}
	_, voiceRes, voiceHeld, err := loadCorpusPackageInputs(root, voice)
	if err != nil {
		t.Fatalf("load voice inputs: %v", err)
	}
	for _, tc := range []struct {
		rel    string
		sha256 string
	}{
		{"schemas/speaker-associate.input.json", "e3bd134c16da482c854eb7dc3eaf5b8ec835e27239ab681c186d4b148bb18a40"},
		{"schemas/speaker-enroll.input.json", "810d4bfa2511f8b5e273c51c0feef90b07facaf0dd32fccdc8a32bc82a59e0f4"},
		{"schemas/vocabulary-correct.input.json", "b4f388ae48f4406a9e527eb7057da4978b510bd38fbd5cf2cea3b2d6e13e84bd"},
	} {
		t.Run("voice_574/"+tc.rel, func(t *testing.T) {
			if got := voice.members[tc.rel].sha256; got != tc.sha256 {
				t.Fatalf("%s sha256 = %s, want %s", tc.rel, got, tc.sha256)
			}
			raw, compiled, unread, err := loadSchema("", voiceRes, voiceHeld, tc.rel, DefaultMaxInputSchemaBytes)
			if err != nil || raw == nil || compiled == nil || unread {
				t.Fatalf("loadSchema(%s): err=%v unread=%v", tc.rel, err, unread)
			}
			if err := checkInputSchemaSize(raw, 0); err != nil {
				t.Fatalf("checkInputSchemaSize(%s): %v", tc.rel, err)
			}
		})
	}

	t.Run("refuses_omitted_declared_schema_and_manifest_row", func(t *testing.T) {
		voice := plugins["id.aiii.voice"]
		m, res, held, err := loadCorpusPackageInputs(root, voice)
		if err != nil {
			t.Fatalf("load voice inputs: %v", err)
		}
		omitted := "schemas/speaker-associate.input.json"
		resCopy := *res
		resCopy.FileDigests = maps.Clone(res.FileDigests)
		delete(resCopy.FileDigests, omitted)
		heldCopy := maps.Clone(held)
		delete(heldCopy, omitted)
		voiceCopy := *voice
		voiceCopy.members = maps.Clone(voice.members)
		delete(voiceCopy.members, omitted)

		_, err = verifyReleasedPluginAdmission(&voiceCopy, m, &resCopy, heldCopy, 0)
		var se *SchemaError
		if !errors.As(err, &se) || se.Operation != "speaker.associate" || se.File != omitted || !strings.Contains(err.Error(), "declared but not in the package") {
			t.Fatalf("want *SchemaError for omitted %s ('declared but not in the package'), got %v", omitted, err)
		}
	})

	t.Run("refuses_post_compile_input_schema_size_bound", func(t *testing.T) {
		voice := plugins["id.aiii.voice"]
		m, res, held, err := loadCorpusPackageInputs(root, voice)
		if err != nil {
			t.Fatalf("load voice inputs: %v", err)
		}
		_, err = verifyReleasedPluginAdmission(voice, m, res, held, 64)
		var se *SchemaError
		var sze *SchemaSizeError
		if !errors.As(err, &se) || !errors.As(err, &sze) {
			t.Fatalf("want *SchemaError wrapping *SchemaSizeError under tightened bound, got %v", err)
		}
	})

	t.Run("refuses_unreferenced_orphan_schema_in_manifest", func(t *testing.T) {
		planning := plugins["id.aiii.planning"]
		m, res, held, err := loadCorpusPackageInputs(root, planning)
		if err != nil {
			t.Fatalf("load planning inputs: %v", err)
		}
		orphanBytes := []byte(`{"type":"object"}`)
		orphanSum := sha256.Sum256(orphanBytes)
		orphanRel := "schemas/orphan.input.json"
		resCopy := *res
		resCopy.FileDigests = maps.Clone(res.FileDigests)
		resCopy.FileDigests[orphanRel] = "sha256:" + hex.EncodeToString(orphanSum[:])
		heldCopy := maps.Clone(held)
		heldCopy[orphanRel] = orphanBytes
		planCopy := *planning
		planCopy.members = maps.Clone(planning.members)
		planCopy.members[orphanRel] = releasedPluginMember{
			kind: "schema", relPath: orphanRel, sourcePath: "schemas/orphan.input.json", sha256: hex.EncodeToString(orphanSum[:]),
		}

		if _, err := verifyReleasedPluginAdmission(&planCopy, m, &resCopy, heldCopy, 0); err == nil || !strings.Contains(err.Error(), "unreferenced schema") {
			t.Fatalf("want unreferenced schema refusal, got %v", err)
		}
	})

	t.Run("refuses_tampered_schema_bytes", func(t *testing.T) {
		voice := plugins["id.aiii.voice"]
		m, res, held, err := loadCorpusPackageInputs(root, voice)
		if err != nil {
			t.Fatalf("load voice inputs: %v", err)
		}
		target := "schemas/speaker-enroll.input.json"
		heldCopy := maps.Clone(held)
		tampered := append([]byte(nil), held[target]...)
		tampered = append(tampered, '\n')
		heldCopy[target] = tampered

		_, err = verifyReleasedPluginAdmission(voice, m, res, heldCopy, 0)
		var se *SchemaError
		var de *EntrypointDigestError
		if !errors.As(err, &se) || !errors.As(err, &de) || de.Member != target {
			t.Fatalf("want *SchemaError wrapping *EntrypointDigestError for %s, got %v", target, err)
		}
	})

	t.Run("refuses_invalid_conflicting_or_duplicate_package_sha256", func(t *testing.T) {
		sumA := strings.Repeat("a", 64)
		sumB := strings.Repeat("b", 64)
		commit := strings.Repeat("1", 40)
		memSum := strings.Repeat("2", 64)
		cases := []struct {
			name, tsv, want string
		}{
			{
				name: "bad_digest",
				tsv:  fmt.Sprintf("id.aiii.test\tnot-a-sha256\trepo\tv0.1.0\t%s\tid.aiii.test.core\t1\tnone\t-\t-\t-\n", commit),
				want: "invalid package_sha256",
			},
			{
				name: "conflicting_for_same_slot",
				tsv: fmt.Sprintf("id.aiii.test\t%s\trepo\tv0.1.0\t%s\tid.aiii.test.core\t1\tdescriptor\tinterfaces/id.aiii.test.core.v1.schema.json\tdescribe:./.\t%s\n", sumA, commit, memSum) +
					fmt.Sprintf("id.aiii.test\t%s\trepo\tv0.1.0\t%s\tid.aiii.test.core\t1\tnone\t-\t-\t-\n", sumB, commit),
				want: "conflicting metadata",
			},
			{
				name: "duplicate_across_slots",
				tsv: fmt.Sprintf("id.aiii.one\t%s\trepo1\tv0.1.0\t%s\tid.aiii.one.core\t1\tnone\t-\t-\t-\n", sumA, commit) +
					fmt.Sprintf("id.aiii.two\t%s\trepo2\tv0.1.0\t%s\tid.aiii.two.core\t1\tnone\t-\t-\t-\n", sumA, commit),
				want: "duplicate package_sha256",
			},
		}
		for _, tc := range cases {
			if _, _, err := parseReleasedPluginsManifest([]byte(tc.tsv)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: want error containing %q, got %v", tc.name, tc.want, err)
			}
		}
	})

	t.Run("refuses_misattributed_schema_interface", func(t *testing.T) {
		m, res, held, err := loadCorpusPackageInputs(root, voice)
		if err != nil {
			t.Fatalf("load voice inputs: %v", err)
		}
		voiceCopy := *voice
		voiceCopy.members = maps.Clone(voice.members)
		target := "schemas/speaker-associate.input.json"
		mem := voiceCopy.members[target]
		mem.interfaceID = "recording.waveform"
		mem.interfaceVer = 1
		voiceCopy.members[target] = mem
		if _, err := verifyReleasedPluginAdmission(&voiceCopy, m, res, held, 0); err == nil || !strings.Contains(err.Error(), "does not reference it") {
			t.Fatalf("want interface misattribution refusal for %s, got %v", target, err)
		}
	})
}
