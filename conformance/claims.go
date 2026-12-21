package conformance

// The rules of the claims report, copied from ext's ledger (webong/ext
// docs/adr-resolve.md, lib/ledger/src/resolve.c: claims_report_valid) for the
// same reason as contract.go: an adapter is held to them here, before ext
// records what it printed.

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"time"
)

// Bounds of one claims report.
const (
	MaxClaims       = 20000
	MaxBindingItems = 64
)

// ClaimsReport is what a claiming adapter prints for `claims`.
type ClaimsReport struct {
	Version    int      `json:"version"`
	Coverage   Coverage `json:"coverage"`
	ObservedAt string   `json:"observed_at"`
	Claims     []Claim  `json:"claims"`
}

// Claim says that one inventory installation provides a capability.
type Claim struct {
	ID              string          `json:"id"`
	Installation    string          `json:"installation"`
	Capability      string          `json:"capability"`
	Version         string          `json:"version"`
	ReportedVersion string          `json:"reported_version,omitempty"`
	Binding         Binding         `json:"binding"`
	Attributes      json.RawMessage `json:"attributes,omitempty"`
}

// Binding is what a consumer is handed for a claim.
type Binding struct {
	Env      map[string]string `json:"env,omitempty"`
	Path     []string          `json:"path,omitempty"`
	Programs map[string]string `json:"programs,omitempty"`
}

var (
	capabilityName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	numericVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*))*$`)
	envName        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	programName    = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)
)

// DecodeClaims reads one claims report and holds it to the rules.
func DecodeClaims(data []byte) (ClaimsReport, error) {
	var report ClaimsReport
	if len(data) > MaxReportBytes {
		return report, ErrTooLarge
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil {
		return report, invalid("%v", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return report, invalid("trailing data")
	}
	return report, report.Validate()
}

// Validate holds a decoded claims report to the rules.
func (r ClaimsReport) Validate() error {
	if r.Version != 1 {
		return invalid("version %d", r.Version)
	}
	if !allowed(r.Coverage.State, r.Coverage.Reason) {
		return invalid("coverage %+v", r.Coverage)
	}
	if _, err := time.Parse(time.RFC3339, r.ObservedAt); err != nil {
		return invalid("observed_at %q", r.ObservedAt)
	}
	if len(r.Claims) > MaxClaims {
		return ErrTooLarge
	}
	if len(r.Claims) > 0 && r.Coverage.State != "complete" && r.Coverage.State != "partial" {
		return invalid("claims under coverage %s", r.Coverage.State)
	}
	seen := map[string]bool{}
	for _, claim := range r.Claims {
		for name, value := range map[string]string{"id": claim.ID, "installation": claim.Installation, "capability": claim.Capability, "version": claim.Version} {
			if err := field(name, value); err != nil {
				return err
			}
		}
		if claim.ReportedVersion != "" {
			if err := field("reported_version", claim.ReportedVersion); err != nil {
				return err
			}
		}
		if seen[claim.ID] {
			return invalid("claim %q twice", claim.ID)
		}
		seen[claim.ID] = true
		if !capabilityName.MatchString(claim.Capability) || len(claim.Capability) > 128 {
			return invalid("capability %q", claim.Capability)
		}
		if !numericVersion.MatchString(claim.Version) {
			return invalid("version %q", claim.Version)
		}
		if err := claim.Binding.validate(); err != nil {
			return err
		}
		if err := object(claim.Attributes); err != nil {
			return invalid("attributes of %q", claim.ID)
		}
	}
	return nil
}

func (b Binding) validate() error {
	if len(b.Env) > MaxBindingItems || len(b.Path) > MaxBindingItems || len(b.Programs) > MaxPrograms {
		return invalid("binding too large")
	}
	for name, value := range b.Env {
		if !envName.MatchString(name) {
			return invalid("env %q", name)
		}
		if err := field("env "+name, value); err != nil {
			return err
		}
	}
	for _, path := range b.Path {
		if err := field("path", path); err != nil {
			return err
		}
		if !absolute(path) && !templated(path) {
			return invalid("path %q", path)
		}
	}
	for name, path := range b.Programs {
		if !programName.MatchString(name) || name == "." || name == ".." {
			return invalid("program %q", name)
		}
		if err := field("program "+name, path); err != nil {
			return err
		}
		if !absolute(path) && !templated(path) {
			return invalid("program %s at %q", name, path)
		}
	}
	return nil
}

// templated accepts a path relative to the installation's root.
func templated(path string) bool {
	const root = "{root}"
	return len(path) >= len(root) && path[:len(root)] == root &&
		(len(path) == len(root) || path[len(root)] == '/' || path[len(root)] == '\\')
}
