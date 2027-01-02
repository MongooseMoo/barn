package config

import "fmt"

const (
	FeatureOutboundNetwork       = "option.OUTBOUND_NETWORK"
	FeatureOpenNetworkConnection = "builtin.open_network_connection"
	FeaturePromoteNumbers        = "option.PROMOTE_NUMBERS"
	FeatureValidIncarnation      = "option.VALID_INCARNATION"
	FeatureProtectWaifSlots      = "option.PROTECT_WAIF_SLOTS"
	FeatureRespondToWaifs        = "option.RESPOND_TO_WAIFS"
	FeatureJSONDiagnostics       = "option.JSON_DIAGNOSTICS"
	FeatureOfflineURLCoding      = "option.OFFLINE_URL_CODING"
)

// Options holds Barn runtime options that affect Toast-compatible semantics.
type Options struct {
	OutboundNetwork bool
	// OutboundAllowlist is operator-owned; nil denies the default restricted ranges.
	OutboundAllowlist *OutboundPolicy
	PromoteNumbers    bool
	// ValidIncarnation admits valid(object, expected incarnation_id), the
	// Mongoose ToastStunt fork's two-argument valid. Stock Toast takes one.
	ValidIncarnation bool
	// Mongoose reserves numbers still referenced by a WAIF owner or class.
	ProtectWaifSlots bool
	// RespondToWaifs makes respond_to() look a waif's verb up on its class and
	// always name the definer, as Mongoose's ToastStunt does. Stock Toast raises
	// E_INVARG for a waif and answers 1 when the object is not readable.
	RespondToWaifs bool
	// JSONDiagnostics includes the Mongoose fork's parser detail in E_INVARG.
	JSONDiagnostics bool
	// OfflineURLCoding lets url_encode() and url_decode() run with outbound
	// networking off, as the Mongoose fork does. Stock Toast raises E_PERM.
	OfflineURLCoding bool
	// Operator-owned directory of pure WIT components. Empty disables loading.
	WASMDirectory string
	// Zero selects the runtime default; these affect scheduling, not MOO semantics.
	AdmissionLimit, AdmissionPrincipalLimit int
	// Maximum wait for an immediately requeued command on the same connection.
	AdmissionCommandYieldMS                         int
	AdmissionInputWeight, AdmissionBackgroundWeight int
	AdmissionAnonymousWeight, AdmissionSystemWeight int
	// Page cache given to each sqlite_open() handle, in KiB. Zero selects
	// DefaultSQLiteCacheKiB. It bounds memory per handle and changes no result.
	SQLiteCacheKiB int
	// ConflictCensus switches on conflict census tracking: each lost commit
	// also records who wrote the version it lost on, where it read the key,
	// whether the value had changed, and the ticks it threw away. It costs
	// time and memory on every transaction and changes no result.
	ConflictCensus bool
	// LoopbackListeners keeps listeners requested by a restored world local.
	LoopbackListeners bool
	// WebSocketCompression lets WebSocket listeners accept a client's offer of
	// permessage-deflate (RFC 7692), keeping the compression window between
	// messages. Each compressed connection holds about 1.2 MB of compressor
	// state; messages under 128 bytes are sent uncompressed. It changes no result.
	WebSocketCompression bool
	// CommitLog saves every change between checkpoints. It changes no result.
	CommitLog CommitLogOptions
	// Nil uses Barn's default build capabilities; a pointer to zero disables all.
	BuiltinCapabilities *Capabilities
}

// DefaultSQLiteCacheKiB is the page cache of a sqlite_open() handle. SQLite's
// own default of 2 MiB makes every scan of a larger database reread it from the
// operating system: the Mongoose sound database is 256 MB and is scanned on
// every `say`, which cost about 125 ms of file reads per command.
const DefaultSQLiteCacheKiB = 256 * 1024

// DefaultGCPercent is the collector target the server runs at when neither its
// --gogc flag nor the GOGC environment variable sets one.
const DefaultGCPercent = 400

const maxSQLiteCacheKiB = 64 * 1024 * 1024

// SQLiteCacheSizeKiB returns the configured page cache, or the default.
func (o Options) SQLiteCacheSizeKiB() int {
	if o.SQLiteCacheKiB == 0 {
		return DefaultSQLiteCacheKiB
	}
	return o.SQLiteCacheKiB
}

// DefaultOptions returns Barn's default runtime options for normal operation.
func DefaultOptions() Options {
	return Options{
		OutboundNetwork:  true,
		PromoteNumbers:   false,
		ValidIncarnation: false,
	}
}

// Validate checks whether the option set is internally consistent.
func (o Options) Validate() error {
	for _, value := range []int{o.AdmissionLimit, o.AdmissionPrincipalLimit, o.AdmissionCommandYieldMS, o.AdmissionInputWeight, o.AdmissionBackgroundWeight, o.AdmissionAnonymousWeight, o.AdmissionSystemWeight} {
		if value < 0 || value > 1000000 {
			return fmt.Errorf("admission settings must be between 0 and 1000000")
		}
	}
	if o.SQLiteCacheKiB < 0 || o.SQLiteCacheKiB > maxSQLiteCacheKiB {
		return fmt.Errorf("SQLITE_CACHE_KIB must be between 0 and %d", maxSQLiteCacheKiB)
	}
	if err := o.CommitLog.validate(); err != nil {
		return err
	}
	if o.Capabilities() & ^DefaultCapabilities() != 0 {
		return fmt.Errorf("unknown builtin capabilities")
	}
	return nil
}

func (o Options) Capabilities() Capabilities {
	if o.BuiltinCapabilities == nil {
		return DefaultCapabilities()
	}
	return *o.BuiltinCapabilities
}

// FeatureMap returns the machine-readable feature keys used by profile
// manifests and conformance metadata gates.
func (o Options) FeatureMap() map[string]any {
	return map[string]any{
		FeatureOutboundNetwork:  o.OutboundNetwork,
		FeaturePromoteNumbers:   o.PromoteNumbers,
		FeatureValidIncarnation: o.ValidIncarnation,
		FeatureProtectWaifSlots: o.ProtectWaifSlots,
		FeatureRespondToWaifs:   o.RespondToWaifs,
		FeatureJSONDiagnostics:  o.JSONDiagnostics,
		FeatureOfflineURLCoding: o.OfflineURLCoding,
	}
}

// FeatureNames returns the MOO-visible feature names exposed by
// server_version("features").
func (o Options) FeatureNames() []string {
	features := []string{
		"64bit",
		// A scheduler capability, independent of worker count. A MOO can
		// yield between claiming a batch and executing its callbacks to
		// avoid replaying them when a concurrent task changes the queue.
		"parallel_tasks",
	}
	if o.OutboundNetwork {
		features = append(features, FeatureOutboundNetwork)
	}
	if o.PromoteNumbers {
		features = append(features, FeaturePromoteNumbers)
	}
	return features
}
