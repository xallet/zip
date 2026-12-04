// Package conformance holds the adapters of this repository to ext's installer
// contracts. contract.go is a copy of the rules of the inventory report
// (webong/ext docs/adr-inventory.md and src/ctx/system/service/inventory),
// held to ext's own fixtures in testdata/inventory/v1. It is a copy because
// the ext module that carries the rules is not tagged yet; once it is, the
// tests can call inventory.Decode from it and this file can go.
package conformance

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// Bounds of one report (testdata/inventory/v1, "limits").
const (
	MaxReportBytes   = 4 << 20
	MaxScopes        = 64
	MaxInstallations = 20000
	MaxInstances     = 5000
	MaxPrograms      = 256
	MaxFieldBytes    = 1024
	Timeout          = 30 * time.Second
)

// Errors of a report, by their shared codes.
var (
	ErrInvalid  = errors.New("inventory: invalid report")
	ErrTooLarge = errors.New("inventory: report too large")
)

// Code returns the shared error code of err, or "" for nil.
func Code(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrTooLarge):
		return "too_large"
	case errors.Is(err, ErrInvalid):
		return "invalid"
	}
	return "io"
}

// Report is what an installer adapter prints for `inventory`.
type Report struct {
	Version       int            `json:"version"`
	Scopes        []Scope        `json:"scopes"`
	Installations []Installation `json:"installations,omitempty"`
	Instances     []Instance     `json:"instances,omitempty"`
}

// Scope is one place the installer manages.
type Scope struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Location   string   `json:"location,omitempty"`
	Coverage   Coverage `json:"coverage"`
	ObservedAt string   `json:"observed_at"`
}

// Coverage is a collection status.
type Coverage struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// Installation is one thing the installer put in a scope.
type Installation struct {
	ID         string          `json:"id"`
	Scope      string          `json:"scope"`
	Kind       string          `json:"kind"`
	Package    string          `json:"package"`
	Version    string          `json:"version,omitempty"`
	Provenance *Provenance     `json:"provenance,omitempty"`
	Programs   []string        `json:"programs,omitempty"`
	Attributes json.RawMessage `json:"attributes,omitempty"`
}

// Provenance says where an installation came from.
type Provenance struct {
	Source    string `json:"source,omitempty"`
	Requested *bool  `json:"requested,omitempty"`
}

// Instance is a copy made from an installation, such as a container.
type Instance struct {
	ID           string          `json:"id"`
	Scope        string          `json:"scope"`
	Kind         string          `json:"kind"`
	Installation string          `json:"installation,omitempty"`
	State        string          `json:"state"`
	Attributes   json.RawMessage `json:"attributes,omitempty"`
}

// Decode reads and validates one report. Unknown fields, trailing data and a
// report over MaxReportBytes are rejected.
func Decode(data []byte) (Report, error) {
	if len(data) > MaxReportBytes {
		return Report{}, ErrTooLarge
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var report Report
	if err := decoder.Decode(&report); err != nil {
		return Report{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return Report{}, fmt.Errorf("%w: trailing data", ErrInvalid)
	}
	if err := report.Validate(); err != nil {
		return Report{}, err
	}
	return report, nil
}

// allowed is ext's capability rule: a state and the reasons that fit it.
func allowed(state, reason string) bool {
	var reasons []string
	switch state {
	case "complete", "partial":
		reasons = []string{""}
	case "permission-denied":
		reasons = []string{"", "permission"}
	case "unsupported":
		reasons = []string{"unsupported", "tool_missing"}
	case "unavailable":
		reasons = []string{"", "permission", "no_device", "tool_missing"}
	}
	for _, candidate := range reasons {
		if reason == candidate {
			return true
		}
	}
	return false
}

// Validate checks the rules of testdata/inventory/v1.
func (r Report) Validate() error {
	if r.Version != 1 {
		return invalid("version %d", r.Version)
	}
	if len(r.Scopes) > MaxScopes || len(r.Installations) > MaxInstallations || len(r.Instances) > MaxInstances {
		return ErrTooLarge
	}
	if len(r.Scopes) == 0 {
		return invalid("no scopes")
	}
	listing := map[string]bool{}
	for i, scope := range r.Scopes {
		if err := field("scope id", scope.ID); err != nil {
			return err
		}
		if _, seen := listing[scope.ID]; seen {
			return invalid("scope %d repeats an id", i)
		}
		switch scope.Kind {
		case "system", "user", "project", "environment":
		default:
			return invalid("scope %d kind", i)
		}
		if len(scope.Location) > MaxFieldBytes || !utf8.ValidString(scope.Location) || hasControl(scope.Location) {
			return invalid("scope %d location", i)
		}
		if !allowed(scope.Coverage.State, scope.Coverage.Reason) {
			return invalid("scope %d coverage", i)
		}
		if _, err := time.Parse(time.RFC3339, scope.ObservedAt); err != nil {
			return invalid("scope %d observed_at", i)
		}
		listing[scope.ID] = scope.Coverage.State == "complete" || scope.Coverage.State == "partial"
	}
	installations := map[[2]string]bool{}
	for i, installation := range r.Installations {
		if err := field("installation id", installation.ID); err != nil {
			return err
		}
		lists, declared := listing[installation.Scope]
		if !declared || !lists {
			return invalid("installation %d scope", i)
		}
		key := [2]string{installation.Scope, installation.ID}
		if installations[key] {
			return invalid("installation %d repeats an id in its scope", i)
		}
		installations[key] = true
		if err := field("installation kind", installation.Kind); err != nil {
			return err
		}
		if err := field("installation package", installation.Package); err != nil {
			return err
		}
		if installation.Version != "" {
			if err := field("installation version", installation.Version); err != nil {
				return err
			}
		}
		if installation.Provenance != nil && installation.Provenance.Source != "" {
			if err := field("provenance source", installation.Provenance.Source); err != nil {
				return err
			}
		}
		if len(installation.Programs) > MaxPrograms {
			return ErrTooLarge
		}
		programs := map[string]bool{}
		for _, program := range installation.Programs {
			if err := field("program", program); err != nil {
				return err
			}
			if !absolute(program) || programs[program] {
				return invalid("installation %d program", i)
			}
			programs[program] = true
		}
		if err := object(installation.Attributes); err != nil {
			return invalid("installation %d attributes", i)
		}
	}
	instances := map[[2]string]bool{}
	for i, instance := range r.Instances {
		if err := field("instance id", instance.ID); err != nil {
			return err
		}
		lists, declared := listing[instance.Scope]
		if !declared || !lists {
			return invalid("instance %d scope", i)
		}
		key := [2]string{instance.Scope, instance.ID}
		if instances[key] {
			return invalid("instance %d repeats an id in its scope", i)
		}
		instances[key] = true
		if err := field("instance kind", instance.Kind); err != nil {
			return err
		}
		if instance.Installation != "" && !installations[[2]string{instance.Scope, instance.Installation}] {
			return invalid("instance %d names an installation the report does not list in its scope", i)
		}
		switch instance.State {
		case "running", "paused", "stopped", "unknown":
		default:
			return invalid("instance %d state", i)
		}
		if err := object(instance.Attributes); err != nil {
			return invalid("instance %d attributes", i)
		}
	}
	return nil
}

func field(name, value string) error {
	if value == "" || len(value) > MaxFieldBytes || !utf8.ValidString(value) || hasControl(value) {
		return invalid("%s", name)
	}
	return nil
}

func hasControl(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// absolute accepts a POSIX path or a Windows drive path, whatever the host is.
func absolute(path string) bool {
	if strings.HasPrefix(path, "/") {
		return true
	}
	return len(path) >= 3 && (path[0]|0x20) >= 'a' && (path[0]|0x20) <= 'z' && path[1] == ':' && (path[2] == '\\' || path[2] == '/')
}

func object(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var value map[string]json.RawMessage
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return ErrInvalid
	}
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}
