package config

import (
	"strings"
	"testing"
)

func TestDefaultOptions(t *testing.T) {
	options := DefaultOptions()
	if !options.OutboundNetwork {
		t.Fatal("default OUTBOUND_NETWORK should be enabled")
	}
	if options.PromoteNumbers {
		t.Fatal("default PROMOTE_NUMBERS should be disabled")
	}
	if options.ValidIncarnation {
		t.Fatal("default VALID_INCARNATION should be disabled")
	}
}

func TestAdmissionConfiguration(t *testing.T) {
	options, err := Parse(strings.NewReader("ADMISSION_LIMIT = 16\nADMISSION_PRINCIPAL_LIMIT = 4\nADMISSION_INPUT_WEIGHT = 3\nADMISSION_BACKGROUND_WEIGHT = 2\nADMISSION_ANONYMOUS_WEIGHT = 1\nADMISSION_SYSTEM_WEIGHT = 2\n"), "admission.conf")
	if err != nil {
		t.Fatal(err)
	}
	if options.AdmissionLimit != 16 || options.AdmissionPrincipalLimit != 4 || options.AdmissionInputWeight != 3 || options.AdmissionBackgroundWeight != 2 || options.AdmissionAnonymousWeight != 1 || options.AdmissionSystemWeight != 2 {
		t.Fatalf("parsed=%+v", options)
	}
	for _, value := range []string{"-1", "1000001", "true", "1.5"} {
		if _, err := Parse(strings.NewReader("ADMISSION_LIMIT = "+value), "admission.conf"); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
	if _, err := Parse(strings.NewReader("ADMISSION_LIMIT = 0"), "admission.conf"); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteCacheConfiguration(t *testing.T) {
	if got := DefaultOptions().SQLiteCacheSizeKiB(); got != DefaultSQLiteCacheKiB {
		t.Fatalf("default cache = %d KiB, want %d", got, DefaultSQLiteCacheKiB)
	}
	options, err := Parse(strings.NewReader("SQLITE_CACHE_KIB = 4096\n"), "sqlite.conf")
	if err != nil {
		t.Fatal(err)
	}
	if got := options.SQLiteCacheSizeKiB(); got != 4096 {
		t.Fatalf("configured cache = %d KiB, want 4096", got)
	}
	for _, value := range []string{"-1", "67108865", "big", "1.5"} {
		if _, err := Parse(strings.NewReader("SQLITE_CACHE_KIB = "+value), "sqlite.conf"); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
}

func TestWebSocketCompressionConfiguration(t *testing.T) {
	if DefaultOptions().WebSocketCompression {
		t.Fatal("default WEBSOCKET_COMPRESSION should be disabled")
	}
	for value, want := range map[string]bool{"0": false, "1": true} {
		options, err := Parse(strings.NewReader("WEBSOCKET_COMPRESSION = "+value+"\n"), "ws.conf")
		if err != nil {
			t.Fatal(err)
		}
		if options.WebSocketCompression != want {
			t.Fatalf("WEBSOCKET_COMPRESSION = %s parsed as %v", value, options.WebSocketCompression)
		}
	}
	if _, err := Parse(strings.NewReader("WEBSOCKET_COMPRESSION = yes"), "ws.conf"); err == nil {
		t.Fatal("accepted yes")
	}
}

func TestConflictCensusConfiguration(t *testing.T) {
	if DefaultOptions().ConflictCensus {
		t.Fatal("default CONFLICT_CENSUS should be disabled")
	}
	for value, want := range map[string]bool{"0": false, "1": true} {
		options, err := Parse(strings.NewReader("CONFLICT_CENSUS = "+value+"\n"), "census.conf")
		if err != nil {
			t.Fatal(err)
		}
		if options.ConflictCensus != want {
			t.Fatalf("CONFLICT_CENSUS = %s parsed as %v", value, options.ConflictCensus)
		}
	}
	for _, value := range []string{"true", "yes", "2"} {
		if _, err := Parse(strings.NewReader("CONFLICT_CENSUS = "+value), "census.conf"); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
}

func TestFeatureMap(t *testing.T) {
	on := Options{OutboundNetwork: true, PromoteNumbers: true, ValidIncarnation: true}.FeatureMap()
	if on[FeatureValidIncarnation] != true {
		t.Fatalf("valid incarnation feature = %v, want true", on[FeatureValidIncarnation])
	}
	if got, present := (Options{}).FeatureMap()[FeatureValidIncarnation]; !present || got != false {
		t.Fatalf("disabled valid incarnation feature = %v (present %v), want false", got, present)
	}
	if on[FeatureOutboundNetwork] != true {
		t.Fatalf("enabled outbound feature = %v, want true", on[FeatureOutboundNetwork])
	}
	if _, present := on[FeatureOpenNetworkConnection]; present {
		t.Fatal("options must not claim builtin availability")
	}
	if on[FeaturePromoteNumbers] != true {
		t.Fatalf("promote feature = %v, want true", on[FeaturePromoteNumbers])
	}

	off := Options{OutboundNetwork: false}.FeatureMap()
	if off[FeatureOutboundNetwork] != false {
		t.Fatalf("disabled outbound feature = %v, want false", off[FeatureOutboundNetwork])
	}
	if _, present := off[FeatureOpenNetworkConnection]; present {
		t.Fatal("options must not claim builtin availability")
	}
}

func TestFeatureNames(t *testing.T) {
	on := Options{OutboundNetwork: true, PromoteNumbers: true}.FeatureNames()
	if !contains(on, FeatureOutboundNetwork) {
		t.Fatalf("enabled feature names %v missing %s", on, FeatureOutboundNetwork)
	}
	if !contains(on, FeaturePromoteNumbers) {
		t.Fatalf("enabled feature names %v missing %s", on, FeaturePromoteNumbers)
	}

	off := Options{OutboundNetwork: false}.FeatureNames()
	if !contains(on, "parallel_tasks") || !contains(off, "parallel_tasks") {
		t.Fatalf("parallel task support must be independent of networking: on=%v off=%v", on, off)
	}
	if contains(off, FeatureOutboundNetwork) {
		t.Fatalf("disabled feature names %v unexpectedly include %s", off, FeatureOutboundNetwork)
	}
	if contains(off, FeatureOpenNetworkConnection) {
		t.Fatal("options must not claim builtin availability")
	}
}

func TestParseOptions(t *testing.T) {
	text := "# comment\nOUTBOUND_NETWORK = 0\nPROMOTE_NUMBERS = 1\nVALID_INCARNATION = 1\n"
	options, err := Parse(strings.NewReader(text), "test.conf")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !options.ValidIncarnation {
		t.Fatal("ValidIncarnation = false, want true")
	}
	if options.OutboundNetwork {
		t.Fatal("OutboundNetwork = true, want false")
	}
	if !options.PromoteNumbers {
		t.Fatal("PromoteNumbers = false, want true")
	}
}

func TestParseRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{name: "true value", text: "OUTBOUND_NETWORK = true\n"},
		{name: "yes value", text: "OUTBOUND_NETWORK = yes\n"},
		{name: "duplicate", text: "OUTBOUND_NETWORK = 1\nOUTBOUND_NETWORK = 0\n"},
		{name: "unknown", text: "FOO = 1\n"},
		{name: "malformed", text: "OUTBOUND_NETWORK 1\n"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(test.text), "bad.conf")
			if err == nil {
				t.Fatal("Parse() error = nil, want error")
			}
			if !strings.Contains(err.Error(), "bad.conf:") {
				t.Fatalf("Parse() error = %q, want source and line", err.Error())
			}
		})
	}
}

func TestParseReportsUnknownOption(t *testing.T) {
	_, err := Parse(strings.NewReader("OUTBOUND_NETWORK = 0\nUNKNOWN_OPT = foo\n"), "bad.conf")
	const want = "bad.conf:2: unknown option UNKNOWN_OPT"
	if err == nil || err.Error() != want {
		t.Fatalf("Parse() error = %v, want %q", err, want)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
