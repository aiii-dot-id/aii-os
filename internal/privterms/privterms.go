package privterms

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/hostcap"
)

const (
	ProfileHost = "host"

	ProfilePublic = "public"

	RoleTools = "tools"

	SidePrivate = "private"

	SidePublic = "public"

	ManifestFileName = "sources.json"

	DefaultHostMinFiles = 1000

	DefaultPublicMinFiles = 1

	binaryPrefixLimit = 8000
	maxSymlinkBytes   = 64 << 10
)

var (
	ErrRepoMismatch = errors.New("repository does not match manifest designation")

	ErrManifestAmbiguous = errors.New("manifest repository binding is ambiguous")

	ErrManifestIndeterminate = errors.New("manifest uniqueness comparison is indeterminate")

	ErrToolsManifestMismatch = errors.New("tools commit tree does not hold the exact manifest blob")
)

func RepoID(role, side string) string {
	return role + ":" + side
}

func validateSide(side string) error {
	if side != SidePrivate && side != SidePublic {
		return fmt.Errorf("refused: invalid repository side %q (want %q or %q)", side, SidePrivate, SidePublic)
	}
	return nil
}

type Term struct {
	N     int
	Kind  string
	Value string
}

type Set struct {
	terms      []Term
	allow      map[string]map[string]map[string]bool
	allowCount int
}

type ManifestEntry struct {
	Role       string
	Kind       string `json:"kind"`
	Repo       string `json:"repo"`
	PublicRepo string `json:"public_repo"`
}

type Manifest struct {
	entries  map[string]ManifestEntry
	rawBytes []byte
	sha256   string
}

func (m *Manifest) SHA256() string {
	if m == nil {
		return ""
	}
	return m.sha256
}

type RepoBinding struct {
	Role            string
	Side            string
	RepoID          string
	ManifestPath    string
	ManifestSHA256  string
	CanonicalCommon string
}

func LoadManifest(path string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", path, err)
	}
	var rawEntries map[string]ManifestEntry
	if err := json.Unmarshal(raw, &rawEntries); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	if len(rawEntries) == 0 {
		return nil, fmt.Errorf("manifest %s registers no repository roles", path)
	}
	entries := make(map[string]ManifestEntry, len(rawEntries))
	for role, entry := range rawEntries {
		trimmedRole := strings.TrimSpace(role)
		if trimmedRole == "" || trimmedRole != role || strings.Contains(role, ":") {
			return nil, fmt.Errorf("manifest %s contains an invalid role key %q", path, role)
		}
		if role == RoleTools {
			return nil, fmt.Errorf("refused: manifest %s defines reserved key %q (tools repository is bound by position via its %s blob, D651.4)", path, RoleTools, ManifestFileName)
		}
		entry.Role = role
		entry.Repo = strings.TrimSpace(entry.Repo)
		entry.PublicRepo = strings.TrimSpace(entry.PublicRepo)
		if entry.Repo == "" && entry.PublicRepo == "" {
			return nil, fmt.Errorf("manifest %s role %q declares neither repo nor public_repo", path, role)
		}
		if entry.Repo != "" && entry.PublicRepo != "" && filepath.Clean(entry.Repo) == filepath.Clean(entry.PublicRepo) {
			return nil, fmt.Errorf("manifest %s role %q binds repo and public_repo to the same path %q", path, role, entry.Repo)
		}
		entries[role] = entry
	}
	sum := sha256.Sum256(raw)
	rawCopy := make([]byte, len(raw))
	copy(rawCopy, raw)
	return &Manifest{
		entries:  entries,
		rawBytes: rawCopy,
		sha256:   hex.EncodeToString(sum[:]),
	}, nil
}

func (m *Manifest) ensureUniqueInManifest(repoPath, scannedCommon, boundRole, boundSide string) error {
	roles := make([]string, 0, len(m.entries))
	for r := range m.entries {
		roles = append(roles, r)
	}
	slices.Sort(roles)
	for _, otherRole := range roles {
		other := m.entries[otherRole]
		for _, pair := range []struct {
			s string
			p string
		}{
			{SidePrivate, other.Repo},
			{SidePublic, other.PublicRepo},
		} {
			if pair.p == "" || (otherRole == boundRole && pair.s == boundSide) {
				continue
			}
			if _, lstatErr := os.Lstat(pair.p); lstatErr != nil {
				if errors.Is(lstatErr, os.ErrNotExist) {
					continue
				}
				return fmt.Errorf("refused: %w: cannot inspect %s (%q): %v",
					ErrManifestIndeterminate, RepoID(otherRole, pair.s), pair.p, lstatErr)
			}
			otherCommon, cerr := canonicalGitCommonDir(pair.p)
			if cerr != nil {
				return fmt.Errorf("refused: %w: cannot resolve %s (%q): %v",
					ErrManifestIndeterminate, RepoID(otherRole, pair.s), pair.p, cerr)
			}
			if otherCommon == scannedCommon {
				return fmt.Errorf("refused: %w: repository %q (git common dir %s) matches both %s and %s in manifest",
					ErrManifestAmbiguous, repoPath, scannedCommon, RepoID(boundRole, boundSide), RepoID(otherRole, pair.s))
			}
		}
	}
	return nil
}

func (m *Manifest) BindRepo(repoPath, role, side string) (*RepoBinding, error) {
	if m == nil || len(m.entries) == 0 {
		return nil, fmt.Errorf("refused: repository manifest is required")
	}
	if role == RoleTools {
		return nil, fmt.Errorf("refused: %w: reserved role %q binds by commit-tree %s blob, not as a manifest key", ErrRepoMismatch, RoleTools, ManifestFileName)
	}
	entry, ok := m.entries[role]
	if !ok {
		return nil, fmt.Errorf("refused: %w: repository role %q is not registered in manifest", ErrRepoMismatch, role)
	}
	if err := validateSide(side); err != nil {
		return nil, err
	}
	declaredPath := entry.Repo
	if side == SidePublic {
		declaredPath = entry.PublicRepo
	}
	if declaredPath == "" {
		return nil, fmt.Errorf("refused: %w: manifest role %q defines no %q side path", ErrRepoMismatch, role, side)
	}

	scannedCommon, err := canonicalGitCommonDir(repoPath)
	if err != nil {
		return nil, fmt.Errorf("refused: resolve scanned repository %q: %w", repoPath, err)
	}
	declaredCommon, err := canonicalGitCommonDir(declaredPath)
	if err != nil {
		return nil, fmt.Errorf("refused: resolve manifest %s:%s path %q: %w", role, side, declaredPath, err)
	}
	if scannedCommon != declaredCommon {
		return nil, fmt.Errorf("refused: %w: repository %q (git common dir %s) does not match manifest %s:%s (%s)",
			ErrRepoMismatch, repoPath, scannedCommon, role, side, declaredCommon)
	}
	if err := m.ensureUniqueInManifest(repoPath, scannedCommon, role, side); err != nil {
		return nil, err
	}

	return &RepoBinding{
		Role:            role,
		Side:            side,
		RepoID:          RepoID(role, side),
		ManifestPath:    declaredPath,
		ManifestSHA256:  m.sha256,
		CanonicalCommon: scannedCommon,
	}, nil
}

func (m *Manifest) BindToolsCommit(repoPath, treeOID, side string) (*RepoBinding, error) {
	if m == nil || len(m.rawBytes) == 0 {
		return nil, fmt.Errorf("refused: repository manifest is required")
	}
	if err := validateSide(side); err != nil {
		return nil, err
	}
	if side != SidePrivate {
		return nil, fmt.Errorf("refused: %w: reserved role %q only permits side %q (got %q)", ErrRepoMismatch, RoleTools, SidePrivate, side)
	}
	scannedCommon, err := canonicalGitCommonDir(repoPath)
	if err != nil {
		return nil, fmt.Errorf("refused: resolve scanned repository %q: %w", repoPath, err)
	}
	if err := m.ensureUniqueInManifest(repoPath, scannedCommon, RoleTools, SidePrivate); err != nil {
		return nil, err
	}

	rawEntry, err := gitOutput(repoPath, "-c", "core.quotePath=off", "ls-tree", "-z", "--full-tree", treeOID, "--", ManifestFileName)
	if err != nil {
		return nil, fmt.Errorf("refused: %w: ls-tree %s for %s: %v", ErrToolsManifestMismatch, treeOID, ManifestFileName, err)
	}
	parts := bytes.Split(bytes.TrimRight(rawEntry, "\x00"), []byte{0})
	if len(rawEntry) == 0 || len(parts) != 1 || len(parts[0]) == 0 {
		return nil, fmt.Errorf("refused: %w: tree %s does not contain %s", ErrToolsManifestMismatch, treeOID, ManifestFileName)
	}
	meta, rel, ok := strings.Cut(string(parts[0]), "\t")
	if !ok || rel != ManifestFileName {
		return nil, fmt.Errorf("refused: %w: unexpected ls-tree entry %q for %s in %s", ErrToolsManifestMismatch, rel, ManifestFileName, treeOID)
	}
	fields := strings.Fields(meta)
	if len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || !isHexOID(fields[2]) {
		return nil, fmt.Errorf("refused: %w: %s in %s is not a regular blob (%q)", ErrToolsManifestMismatch, ManifestFileName, treeOID, meta)
	}
	blobBytes, err := gitOutput(repoPath, "cat-file", "blob", fields[2])
	if err != nil {
		return nil, fmt.Errorf("refused: %w: read %s blob %s: %v", ErrToolsManifestMismatch, ManifestFileName, fields[2], err)
	}
	gotSum := sha256.Sum256(blobBytes)
	gotHex := hex.EncodeToString(gotSum[:])
	if gotHex != m.sha256 || !bytes.Equal(blobBytes, m.rawBytes) {
		return nil, fmt.Errorf("refused: %w: %s in tree %s has sha256 %s, want manifest sha256 %s",
			ErrToolsManifestMismatch, ManifestFileName, treeOID, gotHex, m.sha256)
	}

	return &RepoBinding{
		Role:            RoleTools,
		Side:            SidePrivate,
		RepoID:          RepoID(RoleTools, SidePrivate),
		ManifestPath:    ManifestFileName,
		ManifestSHA256:  m.sha256,
		CanonicalCommon: scannedCommon,
	}, nil
}

func canonicalGitCommonDir(repoPath string) (string, error) {
	if strings.TrimSpace(repoPath) == "" {
		return "", fmt.Errorf("empty repository path")
	}
	absRepo, err := filepath.Abs(repoPath)
	if err != nil {
		return "", fmt.Errorf("abs %q: %w", repoPath, err)
	}
	out, err := gitOutput(absRepo, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	common := filepath.FromSlash(strings.TrimSpace(string(out)))
	if common == "" {
		return "", fmt.Errorf("git rev-parse --git-common-dir returned empty output")
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(absRepo, common)
	}
	resolved, err := filepath.EvalSymlinks(common)
	if err != nil {
		return "", fmt.Errorf("eval symlinks %q: %w", common, err)
	}
	return filepath.Clean(resolved), nil
}

func Parse(src string) (*Set, error) {
	p := &Set{allow: map[string]map[string]map[string]bool{}}
	addAllow := func(repoID, path, term string) {
		if p.allow[repoID] == nil {
			p.allow[repoID] = map[string]map[string]bool{}
		}
		if p.allow[repoID][path] == nil {
			p.allow[repoID][path] = map[string]bool{}
		}
		if !p.allow[repoID][path][term] {
			p.allow[repoID][path][term] = true
			p.allowCount++
		}
	}
	for i, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kind, rest, ok := strings.Cut(line, ":")
		if !ok || rest == "" {
			return nil, fmt.Errorf("terms file line %d: no kind, or nothing after it", i+1)
		}
		switch kind {
		case "word", "sub":
			p.terms = append(p.terms, Term{N: len(p.terms) + 1, Kind: kind, Value: rest})
		case "allow":
			path, term, ok := strings.Cut(rest, ":")
			if !ok || path == "" || term == "" {
				return nil, fmt.Errorf("terms file line %d: an allow line is allow:<path>:<term>", i+1)
			}

			addAllow(RepoID(ProfileHost, SidePrivate), path, term)
		case "allow-repo":
			role, afterRole, ok := strings.Cut(rest, ":")
			if !ok || role == "" || afterRole == "" {
				return nil, fmt.Errorf("terms file line %d: an allow-repo line is allow-repo:<role>:<side>:<path>:<term>", i+1)
			}
			side, afterSide, ok := strings.Cut(afterRole, ":")
			if !ok || (side != SidePrivate && side != SidePublic) || afterSide == "" {
				return nil, fmt.Errorf("terms file line %d: an allow-repo side must be %q or %q", i+1, SidePrivate, SidePublic)
			}
			path, term, ok := strings.Cut(afterSide, ":")
			if !ok || path == "" || term == "" {
				return nil, fmt.Errorf("terms file line %d: an allow-repo line is allow-repo:<role>:<side>:<path>:<term>", i+1)
			}
			addAllow(RepoID(role, side), path, term)
		default:
			return nil, fmt.Errorf("terms file line %d: unknown kind (word, sub, allow or allow-repo)", i+1)
		}
	}
	if len(p.terms) == 0 {
		return nil, fmt.Errorf("the terms file lists no term")
	}
	return p, nil
}

func ParseFile(path string) (*Set, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(src))
}

func (s *Set) AllowCount() int {
	if s == nil {
		return 0
	}
	return s.allowCount
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

func (t Term) holds(line string) bool {
	if t.Kind == "sub" {
		return strings.Contains(line, t.Value)
	}
	for from := 0; ; {
		at := strings.Index(line[from:], t.Value)
		if at < 0 {
			return false
		}
		at += from
		end := at + len(t.Value)
		if (at == 0 || !isWordByte(line[at-1])) && (end == len(line) || !isWordByte(line[end])) {
			return true
		}
		from = at + 1
	}
}

func IsBinary(content []byte) bool {
	head := content
	if len(head) > binaryPrefixLimit {
		head = head[:binaryPrefixLimit]
	}
	return bytes.IndexByte(head, 0) >= 0
}

func (s *Set) Scan(repoID, path string, content []byte) []string {
	var found []string
	var pathAllow map[string]bool
	if repoID != "" {
		if repoAllow := s.allow[repoID]; repoAllow != nil {
			pathAllow = repoAllow[path]
		}
	}
	for i, line := range strings.Split(string(content), "\n") {
		for _, t := range s.terms {
			if !t.holds(line) || pathAllow[t.Value] || pathAllow[t.Kind+":"+t.Value] {
				continue
			}
			found = append(found, fmt.Sprintf("%s:%d contains private term #%d (%s)", path, i+1, t.N, t.Kind))
		}
	}
	return found
}

func DefaultMinFiles(profile string) (int, error) {
	switch profile {
	case ProfileHost:
		return DefaultHostMinFiles, nil
	case ProfilePublic:
		return DefaultPublicMinFiles, nil
	default:
		return 0, fmt.Errorf("unknown profile %q (want %q or %q)", profile, ProfileHost, ProfilePublic)
	}
}

func validateProfile(profile string) error {
	_, err := DefaultMinFiles(profile)
	return err
}

func validateProfileForRepoID(profile, repoID string) error {
	if err := validateProfile(profile); err != nil {
		return err
	}
	if profile == ProfileHost && repoID != RepoID(ProfileHost, SidePrivate) {
		return fmt.Errorf("refused: profile %q is permitted only for %s (got %s)",
			ProfileHost, RepoID(ProfileHost, SidePrivate), repoID)
	}
	return nil
}

func excluded(profile, rel string) bool {
	return profile == ProfileHost && strings.HasPrefix(rel, "docs/")
}

func validateRelPath(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") {
		return fmt.Errorf("refused: unsafe relative path %q", rel)
	}
	if runtime.GOOS == "windows" && strings.Contains(rel, "\\") {
		return fmt.Errorf("refused: unsupported backslash in path %q on Windows", rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("refused: unsafe relative path %q", rel)
		}
	}
	return nil
}

type Report struct {
	Mode             string
	Repo             string
	Role             string
	Side             string
	RepoID           string
	ManifestSHA256   string
	CanonicalCommon  string
	Commit           string
	Tree             string
	Profile          string
	MinFiles         int
	EntriesTotal     int
	BlobsChecked     int
	BlobsBinary      int
	BlobsExcluded    int
	SymlinksChecked  int
	SymlinksExcluded int
	Gitlinks         int
	CheckedPaths     []string
	Findings         []string
}

func (r *Report) ScannedCount() int {
	return r.BlobsChecked + r.SymlinksChecked
}

func (r *Report) FormatSummary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "mode=%s\n", r.Mode)
	fmt.Fprintf(&b, "repo=%s\n", r.Repo)
	fmt.Fprintf(&b, "role=%s\n", r.Role)
	fmt.Fprintf(&b, "side=%s\n", r.Side)
	fmt.Fprintf(&b, "repo_id=%s\n", r.RepoID)
	if r.ManifestSHA256 != "" {
		fmt.Fprintf(&b, "manifest_sha256=%s\n", r.ManifestSHA256)
	}
	if r.CanonicalCommon != "" {
		fmt.Fprintf(&b, "git_common_dir=%s\n", r.CanonicalCommon)
	}
	if r.Commit != "" {
		fmt.Fprintf(&b, "commit=%s\n", r.Commit)
		fmt.Fprintf(&b, "tree=%s\n", r.Tree)
	}
	fmt.Fprintf(&b, "profile=%s\n", r.Profile)
	fmt.Fprintf(&b, "min_files=%d\n", r.MinFiles)
	fmt.Fprintf(&b, "entries_total=%d\n", r.EntriesTotal)
	fmt.Fprintf(&b, "blobs_checked=%d\n", r.BlobsChecked)
	fmt.Fprintf(&b, "blobs_binary=%d\n", r.BlobsBinary)
	fmt.Fprintf(&b, "blobs_excluded=%d\n", r.BlobsExcluded)
	fmt.Fprintf(&b, "symlinks_checked=%d\n", r.SymlinksChecked)
	fmt.Fprintf(&b, "symlinks_excluded=%d\n", r.SymlinksExcluded)
	fmt.Fprintf(&b, "gitlinks=%d\n", r.Gitlinks)
	fmt.Fprintf(&b, "findings=%d\n", len(r.Findings))
	return b.String()
}

type queuedObject struct {
	path      string
	oid       string
	isSymlink bool
}

func ScanCommit(repo, rev, role, side, profile string, manifest *Manifest, minFiles int, terms *Set) (*Report, error) {
	return scanCommitWithHook(repo, rev, role, side, profile, manifest, minFiles, terms, nil)
}

func scanCommitWithHook(repo, rev, role, side, profile string, manifest *Manifest, minFiles int, terms *Set, afterCommitResolve func(commitOID string) error) (*Report, error) {
	if terms == nil {
		return nil, fmt.Errorf("private terms set is required")
	}
	if strings.TrimSpace(repo) == "" {
		return nil, fmt.Errorf("repo path is required")
	}
	if strings.TrimSpace(rev) == "" {
		return nil, fmt.Errorf("commit revision is required")
	}
	if minFiles <= 0 {
		return nil, fmt.Errorf("min-files must be positive, got %d", minFiles)
	}
	if manifest == nil {
		return nil, fmt.Errorf("refused: repository manifest is required")
	}
	if err := validateSide(side); err != nil {
		return nil, err
	}

	var binding *RepoBinding
	var err error
	if role != RoleTools {
		binding, err = manifest.BindRepo(repo, role, side)
		if err != nil {
			return nil, err
		}
		if err := validateProfileForRepoID(profile, binding.RepoID); err != nil {
			return nil, err
		}
	} else {
		if side != SidePrivate {
			return nil, fmt.Errorf("refused: %w: reserved role %q only permits side %q (got %q)", ErrRepoMismatch, RoleTools, SidePrivate, side)
		}
		if err := validateProfileForRepoID(profile, RepoID(RoleTools, SidePrivate)); err != nil {
			return nil, err
		}
	}

	commitBytes, err := gitOutput(repo, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("resolve commit %q: %w", rev, err)
	}
	commitOID := strings.TrimSpace(string(commitBytes))
	if !isHexOID(commitOID) {
		return nil, fmt.Errorf("unexpected commit OID %q for %q", commitOID, rev)
	}
	if afterCommitResolve != nil {
		if err := afterCommitResolve(commitOID); err != nil {
			return nil, fmt.Errorf("afterCommitResolve hook: %w", err)
		}
	}
	treeBytes, err := gitOutput(repo, "rev-parse", "--verify", commitOID+"^{tree}")
	if err != nil {
		return nil, fmt.Errorf("resolve tree for commit %s: %w", commitOID, err)
	}
	treeOID := strings.TrimSpace(string(treeBytes))
	if !isHexOID(treeOID) {
		return nil, fmt.Errorf("unexpected tree OID %q for commit %s", treeOID, commitOID)
	}

	if role == RoleTools {
		binding, err = manifest.BindToolsCommit(repo, treeOID, side)
		if err != nil {
			return nil, err
		}
	}

	entriesRaw, err := gitOutput(repo, "-c", "core.quotePath=off", "ls-tree", "-rz", "--full-tree", treeOID)
	if err != nil {
		return nil, fmt.Errorf("ls-tree %s: %w", treeOID, err)
	}

	rep := &Report{
		Mode:            "commit",
		Repo:            repo,
		Role:            binding.Role,
		Side:            binding.Side,
		RepoID:          binding.RepoID,
		ManifestSHA256:  binding.ManifestSHA256,
		CanonicalCommon: binding.CanonicalCommon,
		Commit:          commitOID,
		Tree:            treeOID,
		Profile:         profile,
		MinFiles:        minFiles,
	}

	var queue []queuedObject
	var gitlinkErrs []string

	for _, entry := range bytes.Split(entriesRaw, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		meta, rel, ok := strings.Cut(string(entry), "\t")
		if !ok || rel == "" {
			return rep, fmt.Errorf("malformed ls-tree entry in %s", treeOID)
		}
		if err := validateRelPath(rel); err != nil {
			return rep, err
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 {
			return rep, fmt.Errorf("malformed ls-tree metadata for %s", rel)
		}
		mode, objType, oid := fields[0], fields[1], fields[2]
		if !isHexOID(oid) {
			return rep, fmt.Errorf("malformed object OID %q for %s", oid, rel)
		}
		rep.EntriesTotal++
		switch mode {
		case "100644", "100755":
			if objType != "blob" {
				return rep, fmt.Errorf("expected blob for %s (mode %s), got %s", rel, mode, objType)
			}
			if excluded(profile, rel) {
				rep.BlobsExcluded++
				continue
			}
			queue = append(queue, queuedObject{path: rel, oid: oid, isSymlink: false})
		case "120000":
			if objType != "blob" {
				return rep, fmt.Errorf("expected blob for symlink %s (mode 120000), got %s", rel, objType)
			}
			if excluded(profile, rel) {
				rep.SymlinksExcluded++
				continue
			}
			queue = append(queue, queuedObject{path: rel, oid: oid, isSymlink: true})
		case "160000":
			if objType != "commit" {
				return rep, fmt.Errorf("expected commit for gitlink %s (mode 160000), got %s", rel, objType)
			}
			rep.Gitlinks++
			gitlinkErrs = append(gitlinkErrs, fmt.Sprintf("%s (%s)", rel, oid))
		default:
			return rep, fmt.Errorf("refused: unsupported Git mode %s at %s", mode, rel)
		}
	}

	if len(queue) > 0 {
		if err := streamAndScanBatch(repo, binding.RepoID, queue, terms, rep); err != nil {
			return rep, err
		}
	}
	slices.Sort(rep.CheckedPaths)

	accounted := rep.BlobsChecked + rep.BlobsBinary + rep.BlobsExcluded +
		rep.SymlinksChecked + rep.SymlinksExcluded + rep.Gitlinks
	if accounted != rep.EntriesTotal {
		return rep, fmt.Errorf("refused: entry count mismatch (accounted=%d, entries_total=%d)", accounted, rep.EntriesTotal)
	}
	if rep.Gitlinks > 0 {
		return rep, fmt.Errorf("refused: %d unscanned gitlink(s) in %s: %s", rep.Gitlinks, treeOID, strings.Join(gitlinkErrs, ", "))
	}
	if rep.EntriesTotal == 0 {
		return rep, fmt.Errorf("refused: empty tree %s", treeOID)
	}
	if rep.ScannedCount() < 1 {
		return rep, fmt.Errorf("refused: zero entries scanned in %s (entries_total=%d, blobs_binary=%d, blobs_excluded=%d, symlinks_excluded=%d)",
			treeOID, rep.EntriesTotal, rep.BlobsBinary, rep.BlobsExcluded, rep.SymlinksExcluded)
	}
	if rep.ScannedCount() < minFiles {
		return rep, fmt.Errorf("refused: scanned %d entries in %s, below min-files floor %d", rep.ScannedCount(), treeOID, minFiles)
	}
	return rep, nil
}

func streamAndScanBatch(repo, repoID string, queue []queuedObject, terms *Set, rep *Report) error {
	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return fmt.Errorf("privterms: subprocess capability unavailable: %s", cap.Reason)
	}
	cmd := cleanGitCmd(repo, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("git cat-file stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("git cat-file stdout pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start git cat-file --batch: %w", err)
	}

	writeDone := make(chan error, 1)
	go func() {
		bw := bufio.NewWriter(stdin)
		var werr error
		for _, q := range queue {
			if _, werr = bw.WriteString(q.oid); werr != nil {
				break
			}
			if werr = bw.WriteByte('\n'); werr != nil {
				break
			}
		}
		if werr == nil {
			werr = bw.Flush()
		}
		if cerr := stdin.Close(); werr == nil {
			werr = cerr
		}
		writeDone <- werr
	}()

	scanErr := consumeBatchStream(bufio.NewReaderSize(stdout, 64*1024), repoID, queue, terms, rep)
	if scanErr != nil {
		_ = stdout.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-writeDone
		_ = cmd.Wait()
		return scanErr
	}
	writeErr := <-writeDone
	waitErr := cmd.Wait()
	if writeErr != nil {
		return fmt.Errorf("write git cat-file --batch stdin: %w", writeErr)
	}
	if waitErr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("git cat-file --batch: %w: %s", waitErr, msg)
		}
		return fmt.Errorf("git cat-file --batch: %w", waitErr)
	}
	return nil
}

func consumeBatchStream(br *bufio.Reader, repoID string, queue []queuedObject, terms *Set, rep *Report) error {
	prefixBuf := make([]byte, binaryPrefixLimit)
	for _, q := range queue {
		headerLine, err := br.ReadString('\n')
		if err != nil {
			return fmt.Errorf("truncated git cat-file header for %s: %w", q.path, err)
		}
		f := strings.Fields(headerLine)
		if len(f) != 3 || f[0] != q.oid || f[1] != "blob" {
			return fmt.Errorf("unexpected git cat-file header for %s: %q", q.path, strings.TrimSpace(headerLine))
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil || size < 0 {
			return fmt.Errorf("invalid git cat-file size for %s: %q", q.path, f[2])
		}

		if q.isSymlink {
			if size > maxSymlinkBytes {
				return fmt.Errorf("refused: oversized symlink blob (%d bytes) at %s", size, q.path)
			}
			data := make([]byte, size)
			if _, err := io.ReadFull(br, data); err != nil {
				return fmt.Errorf("incomplete symlink blob for %s: %w", q.path, err)
			}
			if err := expectNewline(br, q.path); err != nil {
				return err
			}
			if bytes.IndexByte(data, 0) >= 0 {
				return fmt.Errorf("refused: malformed symlink target contains NUL byte at %s", q.path)
			}
			rep.SymlinksChecked++
			rep.CheckedPaths = append(rep.CheckedPaths, q.path)
			rep.Findings = append(rep.Findings, terms.Scan(repoID, q.path, data)...)
			continue
		}

		headLen := int(min(size, int64(binaryPrefixLimit)))
		head := prefixBuf[:headLen]
		if _, err := io.ReadFull(br, head); err != nil {
			return fmt.Errorf("incomplete blob prefix for %s: %w", q.path, err)
		}
		rem := size - int64(headLen)
		if bytes.IndexByte(head, 0) >= 0 {
			if rem > 0 {
				if _, err := io.CopyN(io.Discard, br, rem); err != nil {
					return fmt.Errorf("incomplete binary blob for %s: %w", q.path, err)
				}
			}
			if err := expectNewline(br, q.path); err != nil {
				return err
			}
			rep.BlobsBinary++
			continue
		}

		data := make([]byte, size)
		copy(data, head)
		if rem > 0 {
			if _, err := io.ReadFull(br, data[headLen:]); err != nil {
				return fmt.Errorf("incomplete text blob for %s: %w", q.path, err)
			}
		}
		if err := expectNewline(br, q.path); err != nil {
			return err
		}
		rep.BlobsChecked++
		rep.CheckedPaths = append(rep.CheckedPaths, q.path)
		rep.Findings = append(rep.Findings, terms.Scan(repoID, q.path, data)...)
	}

	if _, err := br.ReadByte(); err != io.EOF {
		return fmt.Errorf("unexpected trailing output from git cat-file --batch")
	}
	return nil
}

func expectNewline(br *bufio.Reader, path string) error {
	b, err := br.ReadByte()
	if err != nil || b != '\n' {
		return fmt.Errorf("missing trailing newline after git blob for %s", path)
	}
	return nil
}

func ScanWorktree(root, role, side, profile string, manifest *Manifest, minFiles int, terms *Set) (*Report, error) {
	if terms == nil {
		return nil, fmt.Errorf("private terms set is required")
	}
	if minFiles <= 0 {
		return nil, fmt.Errorf("min-files must be positive, got %d", minFiles)
	}
	binding, err := manifest.BindRepo(root, role, side)
	if err != nil {
		return nil, err
	}
	if err := validateProfileForRepoID(profile, binding.RepoID); err != nil {
		return nil, err
	}
	return scanWorktreeCore(root, binding.Role, binding.Side, binding.RepoID, binding.ManifestSHA256, binding.CanonicalCommon, profile, minFiles, terms)
}

func ScanWorktreeUnbound(root string, minFiles int, terms *Set) (*Report, error) {
	if terms == nil {
		return nil, fmt.Errorf("private terms set is required")
	}
	if minFiles <= 0 {
		return nil, fmt.Errorf("min-files must be positive, got %d", minFiles)
	}
	return scanWorktreeCore(root, "unbound", "unbound", "", "", "", ProfilePublic, minFiles, terms)
}

func verifyWorktreeTopLevel(root string) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("refused: resolve worktree root %q: %w", root, err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return fmt.Errorf("refused: resolve worktree root %q: %w", root, err)
	}
	out, err := gitOutput(absRoot, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("refused: resolve Git working-tree toplevel for %q: %w", root, err)
	}
	top := filepath.FromSlash(strings.TrimSpace(string(out)))
	if top == "" {
		return fmt.Errorf("refused: %q has no Git working-tree toplevel", root)
	}
	resolvedTop, err := filepath.EvalSymlinks(top)
	if err != nil {
		return fmt.Errorf("refused: resolve Git working-tree toplevel %q: %w", top, err)
	}
	if filepath.Clean(resolvedRoot) != filepath.Clean(resolvedTop) {
		return fmt.Errorf("refused: worktree scan path %q is not the Git repository toplevel %q", root, resolvedTop)
	}
	return nil
}

func scanWorktreeCore(root, role, side, allowRepoID, manifestSHA256, canonicalCommon, profile string, minFiles int, terms *Set) (*Report, error) {
	if err := verifyWorktreeTopLevel(root); err != nil {
		return nil, err
	}
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open repo root %s: %w", root, err)
	}
	defer rootFS.Close()

	out, err := gitOutput(root, "-c", "core.quotePath=off", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	displayRepoID := allowRepoID
	if displayRepoID == "" {
		displayRepoID = "unbound"
	}
	rep := &Report{
		Mode:            "worktree",
		Repo:            root,
		Role:            role,
		Side:            side,
		RepoID:          displayRepoID,
		ManifestSHA256:  manifestSHA256,
		CanonicalCommon: canonicalCommon,
		Profile:         profile,
		MinFiles:        minFiles,
	}
	seen := map[string]bool{}
	for _, raw := range bytes.Split(out, []byte{0}) {
		rel := string(raw)
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		if err := scanWorktreeEntry(rootFS, allowRepoID, rel, profile, terms, rep); err != nil {
			return rep, err
		}
	}
	slices.Sort(rep.CheckedPaths)
	if rep.ScannedCount() < 1 {
		return rep, fmt.Errorf("refused: zero entries scanned in worktree %s", root)
	}
	if rep.ScannedCount() < minFiles {
		return rep, fmt.Errorf("checked %d files — the walk is not reading the tree (min-files %d)", rep.ScannedCount(), minFiles)
	}
	return rep, nil
}

func scanWorktreeEntry(rootFS *os.Root, repoID, rel, profile string, terms *Set, rep *Report) error {
	if err := validateRelPath(rel); err != nil {
		return err
	}

	parts := strings.Split(rel, "/")
	for i := 0; i < len(parts)-1; i++ {
		prefix := filepath.FromSlash(strings.Join(parts[:i+1], "/"))
		pInfo, err := rootFS.Lstat(prefix)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("refused: ancestor %s of %s: %w", prefix, rel, err)
		}
		if pInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refused: symlink ancestor %s in path %s", strings.Join(parts[:i+1], "/"), rel)
		}
		if !pInfo.IsDir() {
			return fmt.Errorf("refused: non-directory ancestor %s in path %s", strings.Join(parts[:i+1], "/"), rel)
		}
	}

	nativeRel := filepath.FromSlash(rel)
	f, isSymlink, err := openWorktreeRegular(rootFS, nativeRel, rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if errors.Is(err, errWorktreeDir) {
			rep.EntriesTotal++
			rep.Gitlinks++
			return fmt.Errorf("refused: unscanned directory/gitlink entry %s", rel)
		}
		return err
	}
	rep.EntriesTotal++
	if isSymlink {
		if excluded(profile, rel) {
			rep.SymlinksExcluded++
			return nil
		}
		target, err := rootFS.Readlink(nativeRel)
		if err != nil {
			return fmt.Errorf("readlink %s: %w", rel, err)
		}
		if strings.IndexByte(target, 0) >= 0 {
			return fmt.Errorf("refused: malformed symlink target contains NUL byte at %s", rel)
		}
		rep.SymlinksChecked++
		rep.CheckedPaths = append(rep.CheckedPaths, rel)
		rep.Findings = append(rep.Findings, terms.Scan(repoID, rel, []byte(target))...)
		return nil
	}
	defer f.Close()

	if excluded(profile, rel) {
		rep.BlobsExcluded++
		return nil
	}

	head := make([]byte, binaryPrefixLimit)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return fmt.Errorf("read %s: %w", rel, err)
	}
	head = head[:n]
	if bytes.IndexByte(head, 0) >= 0 {
		rep.BlobsBinary++
		return nil
	}
	var b []byte
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		b = head
	} else {
		rest, rerr := io.ReadAll(f)
		if rerr != nil {
			return fmt.Errorf("read %s: %w", rel, rerr)
		}
		b = make([]byte, len(head)+len(rest))
		copy(b, head)
		copy(b[len(head):], rest)
	}
	rep.BlobsChecked++
	rep.CheckedPaths = append(rep.CheckedPaths, rel)
	rep.Findings = append(rep.Findings, terms.Scan(repoID, rel, b)...)
	return nil
}

func isHexOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func cleanGitCmd(repo string, args ...string) *exec.Cmd {
	fullArgs := append([]string{"--no-replace-objects", "-C", repo}, args...)
	cmd := exec.Command("git", fullArgs...)
	env := os.Environ()
	filtered := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_REPLACE_REF_BASE":
			continue
		}
		filtered = append(filtered, kv)
	}
	cmd.Env = filtered
	return cmd
}

func gitOutput(repo string, args ...string) ([]byte, error) {
	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return nil, fmt.Errorf("privterms: subprocess capability unavailable: %s", cap.Reason)
	}
	out, err := cleanGitCmd(repo, args...).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	return out, nil
}
