package config

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// LoadFile parses a Barn .conf file.
func LoadFile(path string) (Options, error) {
	file, err := os.Open(path)
	if err != nil {
		return Options{}, err
	}
	defer file.Close()

	return Parse(file, path)
}

// Parse reads KEY = VALUE option assignments from r.
func Parse(r io.Reader, source string) (Options, error) {
	options := DefaultOptions()
	seen := map[string]bool{}
	admission := map[string]*int{
		"ADMISSION_LIMIT":             &options.AdmissionLimit,
		"ADMISSION_PRINCIPAL_LIMIT":   &options.AdmissionPrincipalLimit,
		"ADMISSION_COMMAND_YIELD_MS":  &options.AdmissionCommandYieldMS,
		"ADMISSION_INPUT_WEIGHT":      &options.AdmissionInputWeight,
		"ADMISSION_BACKGROUND_WEIGHT": &options.AdmissionBackgroundWeight,
		"ADMISSION_ANONYMOUS_WEIGHT":  &options.AdmissionAnonymousWeight,
		"ADMISSION_SYSTEM_WEIGHT":     &options.AdmissionSystemWeight,
	}

	commitLog := map[string]*int{
		"COMMIT_LOG_INTERVAL_MS":    &options.CommitLog.IntervalMS,
		"COMMIT_LOG_WARN_BEHIND_MS": &options.CommitLog.WarnBehindMS,
		"COMMIT_LOG_CHECKPOINT_MIB": &options.CommitLog.CheckpointMiB,
	}

	scanner := bufio.NewScanner(r)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return Options{}, parseError(source, lineNumber, "expected KEY = VALUE")
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" || value == "" {
			return Options{}, parseError(source, lineNumber, "expected non-empty key and value")
		}
		if seen[key] {
			return Options{}, parseError(source, lineNumber, fmt.Sprintf("duplicate option %s", key))
		}
		seen[key] = true
		if key == "OUTBOUND_ALLOWLIST" {
			policy, err := parseOutboundPolicy(value)
			if err != nil {
				return Options{}, parseError(source, lineNumber, err.Error())
			}
			options.OutboundAllowlist = policy
			continue
		}
		if key == "WASM_DIRECTORY" {
			options.WASMDirectory = value
			continue
		}
		if key == "BUILTIN_CAPABILITIES" {
			capabilities, err := ParseCapabilities(value)
			if err != nil {
				return Options{}, parseError(source, lineNumber, err.Error())
			}
			options.BuiltinCapabilities = &capabilities
			continue
		}

		if target := admission[key]; target != nil {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return Options{}, parseError(source, lineNumber, "admission setting must be an integer")
			}
			*target = parsed
			continue
		}
		if target := commitLog[key]; target != nil {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return Options{}, parseError(source, lineNumber, key+" must be an integer")
			}
			*target = parsed
			continue
		}
		if key == "COMMIT_LOG_DIRECTORY" {
			options.CommitLog.Directory = value
			continue
		}
		if key == "SQLITE_CACHE_KIB" {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return Options{}, parseError(source, lineNumber, "SQLITE_CACHE_KIB must be an integer")
			}
			options.SQLiteCacheKiB = parsed
			continue
		}
		var booleanOption *bool
		switch key {
		case "OUTBOUND_NETWORK":
			booleanOption = &options.OutboundNetwork
		case "PROMOTE_NUMBERS":
			booleanOption = &options.PromoteNumbers
		case "VALID_INCARNATION":
			booleanOption = &options.ValidIncarnation
		case "PROTECT_WAIF_SLOTS":
			booleanOption = &options.ProtectWaifSlots
		case "RESPOND_TO_WAIFS":
			booleanOption = &options.RespondToWaifs
		case "JSON_DIAGNOSTICS":
			booleanOption = &options.JSONDiagnostics
		case "OFFLINE_URL_CODING":
			booleanOption = &options.OfflineURLCoding
		case "CONFLICT_CENSUS":
			booleanOption = &options.ConflictCensus
		case "COMMIT_LOG":
			booleanOption = &options.CommitLog.Enabled
		case "COMMIT_LOG_IGNORE_DAMAGE":
			booleanOption = &options.CommitLog.IgnoreDamage
		case "WEBSOCKET_COMPRESSION":
			booleanOption = &options.WebSocketCompression
		default:
			return Options{}, parseError(source, lineNumber, fmt.Sprintf("unknown option %s", key))
		}
		parsed, err := parseBool01(value)
		if err != nil {
			return Options{}, parseError(source, lineNumber, fmt.Sprintf("%s must be 0 or 1", key))
		}
		*booleanOption = parsed
	}
	if err := scanner.Err(); err != nil {
		return Options{}, err
	}
	if err := options.Validate(); err != nil {
		return Options{}, err
	}
	return options, nil
}

func parseBool01(value string) (bool, error) {
	switch value {
	case "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("invalid boolean")
	}
}

func parseError(source string, lineNumber int, message string) error {
	if source == "" {
		source = "<input>"
	}
	return fmt.Errorf("%s:%d: %s", source, lineNumber, message)
}
