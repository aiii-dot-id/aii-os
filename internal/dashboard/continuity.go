package dashboard

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type ContinuitySnapshot struct {
	Name      string `json:"name"`
	At        string `json:"at"`
	Record    uint64 `json:"record"`
	OnDemand  bool   `json:"on_demand,omitempty"`
	Encrypted bool   `json:"encrypted,omitempty"`
}

type ContinuityPass struct {
	At           string `json:"at"`
	Outcome      string `json:"outcome"`
	Detail       string `json:"detail,omitempty"`
	Snapshot     string `json:"snapshot,omitempty"`
	FailingSince string `json:"failing_since,omitempty"`
}

type ContinuityView struct {
	Enabled bool `json:"enabled"`
	Safe    bool `json:"safe,omitempty"`

	Waiting         bool                 `json:"waiting,omitempty"`
	BackupKeep      int                  `json:"backup_keep"`
	NextPass        string               `json:"next_pass,omitempty"`
	Snapshots       []ContinuitySnapshot `json:"snapshots"`
	LastPass        *ContinuityPass      `json:"last_pass,omitempty"`
	Encrypting      bool                 `json:"encrypting"`
	Unencrypted     string               `json:"unencrypted,omitempty"`
	UnencryptedText string               `json:"unencrypted_text,omitempty"`
	EscrowCheckedAt string               `json:"escrow_checked_at,omitempty"`
	EscrowStatus    string               `json:"escrow_status,omitempty"`

	EscrowCheckSaid string `json:"escrow_check_said,omitempty"`

	NewKeyOpen   bool `json:"new_key_open,omitempty"`
	EscrowCovers bool `json:"escrow_covers"`

	Successor *ContinuitySuccessor `json:"successor,omitempty"`
	Chain     string               `json:"chain,omitempty"`

	SetAside []ContinuitySetAside `json:"set_aside,omitempty"`

	RestoreFailed string `json:"restore_failed,omitempty"`

	Restored string `json:"restored,omitempty"`

	KeyAbsent bool `json:"key_absent,omitempty"`

	RecordAbsent bool `json:"record_absent,omitempty"`

	KeyUnnamed bool `json:"key_unnamed,omitempty"`

	SnapshotKeyMismatch string `json:"snapshot_key_mismatch,omitempty"`
	SnapshotKeyAbsent   bool   `json:"snapshot_key_absent,omitempty"`

	SecretsOK bool `json:"secrets_ok"`

	ExportOK     bool   `json:"export_ok"`
	ExportWhyNot string `json:"export_why_not,omitempty"`

	IdentityChoice *IdentityChoice `json:"identity_choice,omitempty"`
}

type IdentityChoice struct {
	Files []IdentityChoiceFiles `json:"files"`
}

type IdentityChoiceFiles struct {
	Key      string               `json:"key"`
	What     string               `json:"what"`
	Was      string               `json:"was"`
	Found    []IdentityChoiceFile `json:"found,omitempty"`
	Standard string               `json:"standard,omitempty"`
}

type IdentityChoiceFile struct {
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	Modified string `json:"modified,omitempty"`
}

type ContinuitySetAside struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	Bytes        int64  `json:"bytes"`
	SetAsideAt   string `json:"set_aside_at,omitempty"`
	WasThrough   uint64 `json:"was_through,omitempty"`
	RestoredFrom string `json:"restored_from,omitempty"`
	RestoredTo   uint64 `json:"restored_to,omitempty"`
	PutBackAt    string `json:"put_back_at,omitempty"`
}

type RestorePlan struct {
	Source            string `json:"source"`
	Name              string `json:"name"`
	At                string `json:"at,omitempty"`
	Encrypted         bool   `json:"encrypted,omitempty"`
	RestoredTo        uint64 `json:"restored_to"`
	LiveThrough       int64  `json:"live_through"`
	NoLiveRecord      bool   `json:"no_live_record,omitempty"`
	SetAside          int64  `json:"set_aside"`
	Witnessed         int64  `json:"witnessed"`
	WitnessedSetAside int64  `json:"witnessed_set_aside"`
	WitnessHash       string `json:"witness_hash,omitempty"`
	WitnessURL        string `json:"witness_url,omitempty"`
	Identity          string `json:"identity,omitempty"`
	ConfirmText       string `json:"confirm_text"`
	AsideUnder        string `json:"aside_under"`
}

type ContinuityRequest struct {
	Action string `json:"action"`
	Name   string `json:"name,omitempty"`

	Source  string `json:"source,omitempty"`
	Confirm string `json:"confirm,omitempty"`

	Passphrase string `json:"passphrase,omitempty"`
	Again      string `json:"again,omitempty"`
	FileB64    string `json:"file_b64,omitempty"`

	Picked map[string]string `json:"picked,omitempty"`
}

type ContinuityReply struct {
	Action string          `json:"action"`
	View   *ContinuityView `json:"view,omitempty"`

	Said string `json:"said,omitempty"`

	FileB64  string `json:"file_b64,omitempty"`
	FileName string `json:"file_name,omitempty"`

	Plan       *RestorePlan `json:"plan,omitempty"`
	Restarting bool         `json:"restarting,omitempty"`

	Error string `json:"error,omitempty"`
}

type ContinuityHooks struct {
	Background func(work func()) bool

	View         func() ContinuityView
	Take         func(ctx context.Context) (ContinuityView, error)
	Verify       func(ctx context.Context, name string) (string, error)
	EscrowCreate func(passphrase []byte) (file []byte, name string, err error)
	EscrowCheck  func(sealed, passphrase []byte) (ContinuityView, error)

	EscrowPutBack func(sealed, passphrase []byte) (ContinuityView, error)

	RestorePlan func(source, name string) (RestorePlan, error)
	Restore     func(source, name, confirm string) error

	KeyBack func(sealed, passphrase []byte) error

	SnapshotKeyBack func(sealed, passphrase []byte) (string, error)

	SnapshotKeyNew func() (string, error)

	Download func(name string) (io.ReadCloser, int64, error)

	IdentityChoice      func() *IdentityChoice
	ChooseIdentityFiles func(picked map[string]string) error
}

const maxEscrowFileB64 = 96 << 10

func privateConnection(r *http.Request) bool {
	return r.TLS != nil || remoteIsLoopback(r.RemoteAddr)
}

func remoteIsLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) handleBackups(ctx context.Context, conn carrier, msg ClientMessage, secretsOK bool) {
	s.answerBackups(ctx, msg, secretsOK, s.signedIn(conn),
		func(r ContinuityReply) {
			s.sendMsg(ctx, conn, ServerMessage{RequestID: msg.RequestID, Type: "backups", Backups: &r})
		},
		func(text string) { s.sendErrorFor(ctx, conn, msg.RequestID, text) })
}

const keysNeedToken = "To export the keys, first turn on \"Ask every device to sign in\" in Settings → Access."

func (s *Server) keysExport(signedIn bool) (bool, string) {
	switch {
	case !s.accessRequired():
		return false, keysNeedToken
	case !signedIn:
		return false, "This page isn't signed in. Sign in, then try again."
	}
	return true, ""
}

func (s *Server) answerBackups(ctx context.Context, msg ClientMessage, secretsOK, signedIn bool, send func(ContinuityReply), refuse func(string)) {
	h := s.currentHandler()
	if h == nil || h.Continuity == nil || msg.Backups == nil {
		refuse("backups are not available")
		return
	}
	hooks, req := h.Continuity, *msg.Backups
	exportOK, exportWhyNot := s.keysExport(signedIn)
	reply := func(r ContinuityReply) {
		if r.View != nil {
			r.View.SecretsOK = secretsOK
			r.View.ExportOK, r.View.ExportWhyNot = exportOK, exportWhyNot
			if hooks.IdentityChoice != nil {
				r.View.IdentityChoice = hooks.IdentityChoice()
			}
		}
		r.Action = req.Action
		send(r)
	}
	withView := func(v ContinuityView, err error) {
		r := ContinuityReply{View: &v}
		if err != nil {
			r.Error = err.Error()
		}
		reply(r)
	}
	switch req.Action {
	case "status":
		v := hooks.View()
		reply(ContinuityReply{View: &v})
	case "take":

		if !hooks.background(func() {
			withView(hooks.Take(ctx))
			s.BroadcastStatus()
		}) {
			refuse("this identity is stopping")
		}
	case "verify":
		if !hooks.background(func() {
			said, err := hooks.Verify(ctx, req.Name)
			v := hooks.View()
			r := ContinuityReply{View: &v, Said: said}
			if err != nil {
				r.Error = err.Error()
			}
			reply(r)
		}) {
			refuse("this identity is stopping")
		}
	case "restore_plan":
		if hooks.RestorePlan == nil {
			refuse("restore is not available")
			return
		}
		plan, err := hooks.RestorePlan(req.Source, req.Name)
		v := hooks.View()
		if err != nil {
			reply(ContinuityReply{View: &v, Error: err.Error()})
			return
		}
		reply(ContinuityReply{View: &v, Plan: &plan})
	case "restore":
		if hooks.Restore == nil || h.Restart == nil {
			refuse("restore is not available")
			return
		}
		if err := hooks.Restore(req.Source, req.Name, req.Confirm); err != nil {
			v := hooks.View()
			reply(ContinuityReply{View: &v, Error: err.Error()})
			return
		}

		reply(ContinuityReply{Restarting: true})
		if err := h.Restart(); err != nil {
			reply(ContinuityReply{Error: "The restore is asked for and the restart did not start: " + err.Error() + " Restart the identity and it will be performed."})
		}
	case "identity_choose":
		if hooks.ChooseIdentityFiles == nil || h.Restart == nil {
			refuse("there is no choice of the identity's files to make")
			return
		}
		if err := hooks.ChooseIdentityFiles(req.Picked); err != nil {
			v := hooks.View()
			reply(ContinuityReply{View: &v, Error: err.Error()})
			return
		}

		reply(ContinuityReply{Restarting: true})
		if err := h.Restart(); err != nil {
			reply(ContinuityReply{Error: "The choice is written and the restart did not start: " + err.Error() + " Restart the identity and it will start on the files you chose."})
		}
	case "snapshot_key_new":
		if r, ok := newSnapshotKey(hooks); ok {
			reply(r)
		} else {
			refuse("starting a new snapshot key is not available")
		}
	case "escrow_create", "escrow_check", "snapshot_key_put_back", "key_back", "snapshot_key_back":
		if !secretsOK {
			v := hooks.View()
			reply(ContinuityReply{View: &v, Error: "This connection isn't private, so don't type a passphrase here. Use the AII OS computer, or turn on \"Serve over HTTPS\" in Settings → Access."})
			return
		}

		if req.Action == "escrow_create" && !exportOK {
			v := hooks.View()
			reply(ContinuityReply{View: &v, Error: exportWhyNot})
			return
		}
		pass, again := []byte(req.Passphrase), []byte(req.Again)
		defer wipe(pass)
		defer wipe(again)
		if req.Action == "escrow_create" {
			if !bytes.Equal(pass, again) {
				v := hooks.View()
				reply(ContinuityReply{View: &v, Error: "The two passphrases differ."})
				return
			}
			file, name, err := hooks.EscrowCreate(pass)
			v := hooks.View()
			if err != nil {
				reply(ContinuityReply{View: &v, Error: err.Error()})
				return
			}
			reply(ContinuityReply{View: &v, FileB64: base64.StdEncoding.EncodeToString(file), FileName: name})
			return
		}
		if len(req.FileB64) > maxEscrowFileB64 {
			v := hooks.View()
			reply(ContinuityReply{View: &v, Error: "That file is larger than any escrow file."})
			return
		}
		sealed, err := base64.StdEncoding.DecodeString(req.FileB64)
		if err != nil {
			v := hooks.View()
			reply(ContinuityReply{View: &v, Error: "That file did not arrive whole. Pick it again."})
			return
		}
		if req.Action == "snapshot_key_back" {
			if hooks.SnapshotKeyBack == nil {
				refuse("putting a snapshot key back is not available")
				return
			}
			said, err := hooks.SnapshotKeyBack(sealed, pass)
			v := hooks.View()
			r := ContinuityReply{View: &v, Said: said}
			if err != nil {
				r.Error = err.Error()
			}
			reply(r)
			return
		}
		if req.Action == "key_back" {
			if hooks.KeyBack == nil || h.Restart == nil {
				refuse("putting a key back is not available")
				return
			}
			if err := hooks.KeyBack(sealed, pass); err != nil {
				v := hooks.View()
				reply(ContinuityReply{View: &v, Error: err.Error()})
				return
			}

			reply(ContinuityReply{Restarting: true})
			if err := h.Restart(); err != nil {
				reply(ContinuityReply{Error: "The key is in place and the restart did not start: " + err.Error() + " Restart the identity and it will start under its key."})
			}
			return
		}

		check := hooks.EscrowCheck
		if req.Action == "snapshot_key_put_back" {
			check = hooks.EscrowPutBack
		}
		if check == nil {
			refuse("that act is not available")
			return
		}
		withView(check(sealed, pass))
		s.BroadcastStatus()
	default:
		refuse("backups: unknown action")
	}
}

func newSnapshotKey(hooks *ContinuityHooks) (ContinuityReply, bool) {
	if hooks.SnapshotKeyNew == nil {
		return ContinuityReply{}, false
	}
	said, err := hooks.SnapshotKeyNew()
	v := hooks.View()
	r := ContinuityReply{View: &v, Said: said}
	if err != nil {
		r.Error = err.Error()
	}
	return r, true
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

type RestoreNewKeys struct {
	Identity string `json:"identity"`

	HoldsSnapshotKey bool `json:"holds_snapshot_key"`
}

type RestoreNewDone struct {
	Identity   string `json:"identity"`
	RestoredTo uint64 `json:"restored_to"`
	Witnessed  int64  `json:"witnessed"`

	Portable *PortableRestored `json:"portable,omitempty"`
}

type PortableRestored struct {
	SettingsApplied           []string          `json:"settings_applied,omitempty"`
	SettingsRefused           map[string]string `json:"settings_refused,omitempty"`
	SettingsDurabilityWarning string            `json:"settings_durability_warning,omitempty"`

	NotCarried []string `json:"not_carried,omitempty"`

	Plugins []PortablePlugin `json:"plugins,omitempty"`

	ReadErrors map[string]string `json:"read_errors,omitempty"`
}

type PortablePlugin struct {
	ID              string `json:"id"`
	Version         string `json:"version"`
	Outcome         string `json:"outcome"`
	OfferedVersion  string `json:"offered_version,omitempty"`
	OfferedSHA256   string `json:"offered_sha256,omitempty"`
	SameVersionDiff bool   `json:"same_version_diff,omitempty"`
	WaitsForStart   bool   `json:"waits_for_start,omitempty"`
	Why             string `json:"why,omitempty"`
}

type RestoreNewRequest struct {
	Action     string          `json:"action"`
	FileB64    string          `json:"file_b64,omitempty"`
	Passphrase string          `json:"passphrase,omitempty"`
	Snapshot   string          `json:"snapshot,omitempty"`
	Provider   *GenesisRequest `json:"provider,omitempty"`
}

type RestoreNewBegun struct {
	Identity string `json:"identity,omitempty"`

	Received []string `json:"received,omitempty"`
}

type RestoreNewReply struct {
	Action     string           `json:"action"`
	Begun      *RestoreNewBegun `json:"begun,omitempty"`
	Keys       *RestoreNewKeys  `json:"keys,omitempty"`
	Done       *RestoreNewDone  `json:"done,omitempty"`
	Withdrawn  bool             `json:"withdrawn,omitempty"`
	Snapshots  []string         `json:"snapshots,omitempty"`
	Error      string           `json:"error,omitempty"`
	KeyRefused bool             `json:"key_refused,omitempty"`

	SecretsOK bool `json:"secrets_ok"`
}

type RestoreNewHooks struct {
	Keys    func(sealed, passphrase []byte) (RestoreNewKeys, error)
	Upload  func(snapshot, member string, body io.Reader) error
	Restore func(ctx context.Context, snapshot string, provider *GenesisRequest) (RestoreNewDone, error)

	UploadIdle func() time.Duration

	Begun    func() *RestoreNewBegun
	Withdraw func() ([]string, error)
}

type RestoreNewRefusal struct {
	Reason string
	Text   string
}

func (e *RestoreNewRefusal) Error() string { return e.Text }

const (
	RestoreNewStands = "restore_stands"

	RestoreNewNone         = "no_restore"
	RestoreNewNotFirstBoot = "not_first_boot"
	RestoreNewNotItsKey    = "not_its_key"
)

const DefaultRestoreUploadIdle = 120 * time.Second

type RestoreUploadIdle struct{ Wait time.Duration }

func (e *RestoreUploadIdle) Error() string {
	return fmt.Sprintf("nothing of the upload arrived for %s", e.Wait)
}

type arrivingBody struct {
	body io.Reader
	rc   *http.ResponseController
	wait time.Duration
}

func (b *arrivingBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		if derr := b.rc.SetReadDeadline(time.Now().Add(b.wait)); derr != nil && err == nil {
			err = derr
		}
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = &RestoreUploadIdle{Wait: b.wait}
	}
	return n, err
}

const notPrivate = "This connection is not private: a passphrase, or an identity in the clear, would cross the network. Open this page on the machine itself, or serve the dashboard with TLS, and come back."

func (s *Server) answerRestoreNew(ctx context.Context, msg ClientMessage, secretsOK bool, send func(RestoreNewReply), refuse func(string)) {
	h := s.currentHandler()
	if h == nil || h.RestoreNew == nil || msg.RestoreNew == nil {
		refuse("restoring an identity is offered at first boot only")
		return
	}
	req := *msg.RestoreNew
	reply := func(r RestoreNewReply) { r.Action, r.SecretsOK = req.Action, secretsOK; send(r) }
	if req.Action == "hello" {

		var r RestoreNewReply
		if secretsOK && h.RestoreNew.Begun != nil {
			r.Begun = h.RestoreNew.Begun()
		}
		reply(r)
		return
	}
	if !secretsOK {
		reply(RestoreNewReply{Error: notPrivate})
		return
	}
	switch req.Action {
	case "keys":
		pass := []byte(req.Passphrase)
		defer wipe(pass)
		if len(req.FileB64) > maxEscrowFileB64 {
			reply(RestoreNewReply{Error: "That file is larger than any escrow file."})
			return
		}
		sealed, err := base64.StdEncoding.DecodeString(req.FileB64)
		if err != nil {
			reply(RestoreNewReply{Error: "That file did not arrive whole. Pick it again."})
			return
		}
		keys, err := h.RestoreNew.Keys(sealed, pass)
		if err != nil {
			reply(RestoreNewReply{Error: err.Error()})
			return
		}
		reply(RestoreNewReply{Keys: &keys})
	case "restore":

		if !s.background(h, func() {
			done, err := h.RestoreNew.Restore(ctx, req.Snapshot, req.Provider)
			if err != nil {
				reply(RestoreNewReply{Error: err.Error(), KeyRefused: errors.Is(err, llm.ErrInvalidAPIKey)})
				return
			}
			reply(RestoreNewReply{Done: &done})
			s.BroadcastStatus()
		}) {
			reply(RestoreNewReply{Error: "this identity is stopping"})
		}
	case "withdraw":
		if h.RestoreNew.Withdraw == nil {
			refuse("withdrawing a restore is not offered here")
			return
		}

		if !s.background(h, func() {
			snapshots, err := h.RestoreNew.Withdraw()
			if err != nil {
				reply(RestoreNewReply{Error: err.Error()})
				return
			}
			reply(RestoreNewReply{Withdrawn: true, Snapshots: snapshots})
		}) {
			reply(RestoreNewReply{Error: "this identity is stopping"})
		}
	default:
		refuse("restore: unknown action")
	}
}

func (s *Server) handleRestoreUpload(w http.ResponseWriter, r *http.Request) {
	refuse := func(code int, text string) { http.Error(w, text, code) }
	if !s.tokenAuthorized(r) {
		refuse(http.StatusUnauthorized, "this page isn't signed in. Sign in, then try again")
		return
	}
	if o := r.Header.Get("Origin"); o != "" && !sameSiteAs(o, r.Host) {
		refuse(http.StatusForbidden, "this request came from another site")
		return
	}
	if !privateConnection(r) {
		refuse(http.StatusForbidden, notPrivate)
		return
	}
	h := s.currentHandler()
	if h == nil || h.RestoreNew == nil || h.RestoreNew.Upload == nil {
		refuse(http.StatusNotFound, "restoring an identity is offered at first boot only")
		return
	}

	wait := DefaultRestoreUploadIdle
	if h.RestoreNew.UploadIdle != nil {
		wait = h.RestoreNew.UploadIdle()
	}
	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Now().Add(wait)); err != nil {
		logsink.Error("restore.error", "an upload's connection takes no read deadline (%v): refused, since nothing would end it if it stalled", err)
		refuse(http.StatusInternalServerError, "This connection cannot be given a time limit, so an upload over it that stopped would never end. Nothing was received.")
		return
	}
	body := &arrivingBody{body: r.Body, rc: rc, wait: wait}
	if err := h.RestoreNew.Upload(r.URL.Query().Get("snapshot"), r.URL.Query().Get("member"), body); err != nil {
		refuse(http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSnapshotDownload(w http.ResponseWriter, r *http.Request) {
	if !s.downloadAdmitted(w, r) {
		return
	}
	h := s.currentHandler()
	if h == nil || h.Continuity == nil || h.Continuity.Download == nil {
		http.Error(w, "downloading a snapshot is not available", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxDownloadForm)
	name := r.PostFormValue("name")
	file, size, err := h.Continuity.Download(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer file.Close()

	serveDownload(w, file, size, "application/octet-stream", name, "snapshot")
}

const maxDownloadForm = 4 << 10

func (h *ContinuityHooks) background(work func()) bool {
	if h.Background == nil {
		return false
	}
	return h.Background(work)
}

type ContinuitySuccessor struct {
	Record   string `json:"record"`
	SetAside string `json:"set_aside"`
	Checked  string `json:"checked,omitempty"`
}
