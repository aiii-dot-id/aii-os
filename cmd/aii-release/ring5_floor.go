package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
)

const defaultRing5FirewallURL = "https://firewall.aiii.id"

var ring5FloorWriteRecord func(path string, data []byte, perm os.FileMode) (bool, error)

type ring5FloorRecord struct {
	CheckedAtUTC                         string   `json:"checked_at_utc"`
	FirewallURL                          string   `json:"firewall_url"`
	LiveManifestSHA256                   string   `json:"live_manifest_sha256"`
	LiveArtifactVersion                  string   `json:"live_artifact_version"`
	LiveArtifactHash                     string   `json:"live_artifact_hash"`
	LiveKeyID                            string   `json:"live_key_id"`
	LiveSupersedesArtifactHashes         []string `json:"live_supersedes_artifact_hashes"`
	LiveRevokedArtifactHashes            []string `json:"live_revoked_artifact_hashes"`
	LiveRevokedKeyIDs                    []string `json:"live_revoked_key_ids"`
	PreviousShippedRetiredArtifactHashes []string `json:"previous_shipped_retired_artifact_hashes"`
	PreviousShippedRevokedKeyIDs         []string `json:"previous_shipped_revoked_key_ids"`
	CandidateShippedRetiredArtifactHash  []string `json:"candidate_shipped_retired_artifact_hashes"`
	CandidateShippedRevokedKeyIDs        []string `json:"candidate_shipped_revoked_key_ids"`
	BaselineNote                         string   `json:"baseline_note,omitempty"`
}

func runRing5Floor(args []string, stdout, stderr *os.File) int {
	return runRing5FloorWith(
		args,
		defaultRing5FirewallURL,
		genesis.ShippedRing5RetiredHashes(),
		genesis.ShippedRing5RevokedKeys(),
		stdout,
		stderr,
	)
}

func runRing5FloorWith(args []string, firewallURL string, candHashes, candKeys []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("ring5-floor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	prevHashesPath := fs.String("prev-retired-hashes", "", "previous published release's internal/genesis/ring5_retired.json (omit for first release baseline)")
	prevKeysPath := fs.String("prev-revoked-keys", "", "previous published release's internal/genesis/ring5_revoked_keys.json (omit for first release baseline)")
	outPath := fs.String("out", "", "path to write the bound JSON cut record (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || firewallURL == "" || *outPath == "" {
		fmt.Fprintln(stderr, "usage: aii-release ring5-floor [-prev-retired-hashes FILE] [-prev-revoked-keys FILE] -out FILE")
		return 2
	}

	var prevHashes []string
	if *prevHashesPath != "" {
		raw, err := os.ReadFile(*prevHashesPath)
		if err != nil {
			fmt.Fprintf(stderr, "ring5-floor: read previous retired hashes: %v\n", err)
			return 1
		}
		prevHashes, err = genesis.ParseRing5RetiredFloor(raw)
		if err != nil {
			fmt.Fprintf(stderr, "ring5-floor: previous retired hashes: %v\n", err)
			return 1
		}
	}

	var prevKeys []string
	if *prevKeysPath != "" {
		raw, err := os.ReadFile(*prevKeysPath)
		if err != nil {
			fmt.Fprintf(stderr, "ring5-floor: read previous revoked keys: %v\n", err)
			return 1
		}
		prevKeys, err = genesis.ParseRing5RevokedKeys(raw)
		if err != nil {
			fmt.Fprintf(stderr, "ring5-floor: previous revoked keys: %v\n", err)
			return 1
		}
	}

	_, live, err := genesis.NewClient("", firewallURL, "").FetchRing5WithRetirement()
	if err != nil {
		fmt.Fprintf(stderr, "ring5-floor: live Ring 5 fetch and verification failed: %v\n", err)
		return 1
	}

	if err := genesis.CheckRing5RetiredHashCut(prevHashes, candHashes, live); err != nil {
		fmt.Fprintf(stderr, "ring5-floor: retired artifact hash floor check failed: %v\n", err)
		return 1
	}
	if err := genesis.CheckRing5RevokedKeyCut(prevKeys, candKeys, live); err != nil {
		fmt.Fprintf(stderr, "ring5-floor: revoked key floor check failed: %v\n", err)
		return 1
	}

	nonNil := func(s []string) []string {
		if len(s) == 0 {
			return []string{}
		}
		cp := slices.Clone(s)
		slices.Sort(cp)
		return cp
	}

	rec := ring5FloorRecord{
		CheckedAtUTC:                         time.Now().UTC().Format(time.RFC3339),
		FirewallURL:                          firewallURL,
		LiveManifestSHA256:                   live.ManifestSHA256,
		LiveArtifactVersion:                  live.ArtifactVersion,
		LiveArtifactHash:                     live.ArtifactHash,
		LiveKeyID:                            live.KeyID,
		LiveSupersedesArtifactHashes:         nonNil(live.SupersedesArtifactHashes),
		LiveRevokedArtifactHashes:            nonNil(live.RevokedArtifactHashes),
		LiveRevokedKeyIDs:                    nonNil(live.RevokedKeyIDs),
		PreviousShippedRetiredArtifactHashes: nonNil(prevHashes),
		PreviousShippedRevokedKeyIDs:         nonNil(prevKeys),
		CandidateShippedRetiredArtifactHash:  nonNil(candHashes),
		CandidateShippedRevokedKeyIDs:        nonNil(candKeys),
	}
	if *prevHashesPath == "" && *prevKeysPath == "" {
		rec.BaselineNote = "first release carrying cumulative Ring 5 retired-artifact and revoked-key floors: retention starts from this verified baseline onward"
	}

	encoded, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "ring5-floor: encode cut record: %v\n", err)
		return 1
	}
	encoded = append(encoded, '\n')
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		fmt.Fprintf(stderr, "ring5-floor: create record directory: %v\n", err)
		return 1
	}
	var published bool
	var writeErr error
	if ring5FloorWriteRecord != nil {
		published, writeErr = ring5FloorWriteRecord(*outPath, encoded, 0o644)
	} else {
		published, writeErr = atomicfile.WriteReplace(*outPath, encoded, 0o644)
	}
	if writeErr != nil {
		if published {
			fmt.Fprintf(stderr, "ring5-floor: cut record %s published; replacement reported an error: %v\n", *outPath, writeErr)
		} else {
			fmt.Fprintf(stderr, "ring5-floor: cut record %s not published: %v\n", *outPath, writeErr)
		}
		return 1
	}
	recSum := sha256.Sum256(encoded)
	fmt.Fprintf(stdout, "RING5_FLOOR_PASS manifest_sha256=%s record_sha256=%s retired_hashes=%d revoked_keys=%d\n",
		live.ManifestSHA256, hex.EncodeToString(recSum[:]), len(candHashes), len(candKeys))
	return 0
}
