package broker

import (
	"time"

	"github.com/aiii-dot-id/aii-os/internal/bbb"
)

const (
	methodInvokeCall = "invoke-call"

	opHTTPGet = "http.get"
	opKVPut   = "kv.put"

	opHTTPPost   = "http.post"
	opHTTPPut    = "http.put"
	opHTTPPatch  = "http.patch"
	opHTTPDelete = "http.delete"

	opHTTPRead  = "http.read"
	opHTTPClose = "http.close"
	opKVGet     = "kv.get"
	opKVDelete  = "kv.delete"

	opVoiceObserve = "voice.observe"

	opKVList = "kv.list"

	opEmbeddingsCreate = "embeddings.create"

	opSettingsGet = "settings.get"

	opToolsPublish  = "tools.publish"
	opToolsWithdraw = "tools.withdraw"

	capToolsPublish = "tools.publish"

	capNetOutbound = "net.outbound"

	capNetLocal = "net.local"

	capRing4KV = "ring4.kv"

	capVoiceObserve = "voice.observe"

	capModelEmbeddings = "model.embeddings"
)

const (
	maxUtteranceBytes = 16 << 10

	maxSpeakerLabelBytes = 64

	reasonNotInEnvelope = "CAPABILITY_NOT_IN_STATIC_ENVELOPE"
	reasonPolicyDeny    = "POLICY_DENY"

	reasonValidationDeny = "VALIDATION_DENY"
	reasonTierDenied     = "capability_policy_denied"

	reasonOpNotAllowed = "OPERATION_NOT_ALLOWED_FOR_CAPABILITY"

	reasonTargetInvalid      = "OPERATION_TARGET_INVALID"
	reasonArgumentInvalid    = "OPERATION_ARGUMENT_INVALID"
	reasonNetUnknownArgument = "NET_UNKNOWN_ARGUMENT"
	reasonNetResponseTooBig  = "NET_RESPONSE_TOO_LARGE"
	reasonNetRemoteFailed    = "NET_REMOTE_OUTCOME_FAILED"
	reasonNetTimeoutLimit    = "NET_TIMEOUT_LIMIT_EXCEEDED"
	reasonAuthInvalid        = "NET_AUTH_PROFILE_INVALID"
	reasonAuthUnavailable    = "NET_AUTH_PROFILE_UNAVAILABLE"
	reasonAuthScopeMismatch  = "NET_AUTH_PROFILE_SCOPE_MISMATCH"
	reasonAuthSecretMissing  = "NET_AUTH_PROFILE_SECRET_UNAVAILABLE"
	reasonAuthNotAdmitted    = "NET_AUTH_PROFILE_NOT_ADMITTED"
	reasonAuthRequiresHTTPS  = "NET_AUTH_PROFILE_REQUIRES_HTTPS"

	reasonAuthDisconnected = "NET_AUTH_PROFILE_DISCONNECTED"
	reasonNetHeaderInvalid = "NET_HEADER_INVALID"

	reasonNetEffectUnknown = "NET_EFFECT_UNKNOWN"

	reasonNetRequestTooBig = "NET_REQUEST_TOO_LARGE"

	reasonNetStreamLimit = "NET_STREAM_LIMIT_EXCEEDED"

	reasonKVNotFound      = "KV_NOT_FOUND"
	reasonKVValueTooLarge = "KV_VALUE_TOO_LARGE"
	reasonKVQuotaExceeded = "KV_QUOTA_EXCEEDED"

	statusSucceeded = "succeeded"
	statusFailed    = "failed"
	statusDenied    = "denied"
	deniedAtCapEval = "capability_evaluation"

	bearerPrefix = "Bearer "
)

func NoEffect(reason string) bool {
	switch reason {
	case reasonNotInEnvelope, reasonPolicyDeny, reasonTierDenied, reasonOpNotAllowed,
		reasonTargetInvalid, reasonArgumentInvalid, reasonNetUnknownArgument,
		reasonNetTimeoutLimit, reasonNetRequestTooBig, reasonNetHeaderInvalid,
		reasonAuthInvalid, reasonAuthUnavailable, reasonAuthScopeMismatch,
		reasonAuthSecretMissing, reasonAuthNotAdmitted, reasonAuthRequiresHTTPS,
		reasonAuthDisconnected:
		return true
	}
	return false
}

const (
	DefaultMaxResponseBytes = 768 << 10

	maxOperationResultBytes = bbb.MaxControlFrameBytes - 8192

	DefaultMaxRequestBytes = 256 << 10

	MaxRequestHeaders     = 16
	MaxRequestHeaderBytes = 4096

	MaxCredentialBytes = MaxRequestHeaderBytes - len(bearerPrefix)

	MaxStreamChunkBytes = 64 << 10

	DefaultMaxStreamBytes = 8 << 20

	MaxOpenStreams = 4

	DefaultHTTPTimeout = 10 * time.Second
	MaxHTTPTimeout     = bbb.MaxHTTPTimeout

	DefaultMaxKVKeyBytes = 256

	DefaultMaxKVValueBytes = 64 << 10

	DefaultMaxKVKeys = 256

	DefaultMaxKVTotalBytes = 1 << 20
)

const SchemeOAuth2 = "oauth2"

const CustomContract = "custom"

const (
	EffectPerformed    = "performed"
	EffectNotPerformed = "not-performed"
	EffectUnknown      = "unknown"
)

const retryHintUnavailable = "retry hint unavailable: no usable Retry-After"

const (
	EffectsReadInternal  = "read.internal"
	EffectsReadExternal  = "read.external"
	EffectsWriteLocal    = "write.local"
	EffectsWriteExternal = "write.external"
	EffectsExec          = "exec"
)

const opInvokeResult = "invoke.result"

const slowStorageCallDefault = time.Second

const rpcForbidden = -32000

const (
	maxEmbedInputs     = 16
	maxEmbedInputBytes = 8 << 10
)

const (
	ReasonNetEffectUnknown = reasonNetEffectUnknown
	ReasonArgumentInvalid  = reasonArgumentInvalid
)

const CredentialPlaceholder = "{credential}"
