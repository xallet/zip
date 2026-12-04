package conformance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type fixtureCases struct {
	Limits struct {
		ReportBytes             int `json:"report_bytes"`
		Scopes                  int `json:"scopes"`
		Installations           int `json:"installations"`
		Instances               int `json:"instances"`
		ProgramsPerInstallation int `json:"programs_per_installation"`
		FieldBytes              int `json:"field_bytes"`
		TimeoutSeconds          int `json:"timeout_seconds"`
	} `json:"limits"`
	Reports []struct {
		Name   string          `json:"name"`
		Report json.RawMessage `json:"report"`
		Code   *string         `json:"code"`
	} `json:"reports"`
}

func loadFixtures(t *testing.T) fixtureCases {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "inventory", "v1", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases fixtureCases
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

// The copy of the contract keeps ext's bounds.
func TestContractLimits(t *testing.T) {
	c := loadFixtures(t).Limits
	got := []int{c.ReportBytes, c.Scopes, c.Installations, c.Instances, c.ProgramsPerInstallation, c.FieldBytes, c.TimeoutSeconds}
	want := []int{MaxReportBytes, MaxScopes, MaxInstallations, MaxInstances, MaxPrograms, MaxFieldBytes, int(Timeout.Seconds())}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("limits %v, want %v", got, want)
	}
}

// The copy of the contract accepts and rejects exactly what ext's fixtures say.
func TestContractReports(t *testing.T) {
	cases := loadFixtures(t)
	if len(cases.Reports) == 0 {
		t.Fatal("no report fixtures")
	}
	for _, tc := range cases.Reports {
		t.Run(tc.Name, func(t *testing.T) {
			_, err := Decode(tc.Report)
			want := ""
			if tc.Code != nil {
				want = *tc.Code
			}
			if got := Code(err); got != want {
				t.Fatalf("code %q (%v), want %q", got, err, want)
			}
		})
	}
}
