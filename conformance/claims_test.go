package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// The adapters that declare claims, by directory, with their executable.
var claimAdapters = map[string]string{
	"android": "ctx-android",
	"xcode":   "ctx-xcode",
	"jvm":     "ctx-jvm",
}

// row is one installation as ext hands it to a claiming adapter: the
// installation the installer reported, with what the ledger adds to it
// (lib/ledger/src/resolve.c: collect_inventory).
type row struct {
	Installation
	VertexID      string `json:"vertex_id"`
	Installer     string `json:"installer"`
	ScopeKind     string `json:"scope_kind"`
	ScopeLocation string `json:"scope_location"`
	Root          string `json:"root"`
	Coverage      string `json:"coverage"`
	ObservedAt    string `json:"observed_at"`
}

// rows turns an installer's inventory report into the rows ext passes on, one
// vertex ID for each installation. Like the ledger, it takes an installation's
// root from its root or location attribute, then from its scope's location.
func rows(t *testing.T, installer string, report Report) []row {
	t.Helper()
	var list []row
	for _, installation := range report.Installations {
		scope, _ := scopeByID(report, installation.Scope)
		root := scope.Location
		if len(installation.Attributes) > 0 {
			var attrs map[string]any
			if err := json.Unmarshal(installation.Attributes, &attrs); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"location", "root"} {
				if value, ok := attrs[key].(string); ok && value != "" {
					root = value
				}
			}
		}
		list = append(list, row{
			Installation:  installation,
			VertexID:      installer + ":" + installation.Scope + ":" + installation.ID,
			Installer:     installer,
			ScopeKind:     scope.Kind,
			ScopeLocation: scope.Location,
			Root:          root,
			Coverage:      scope.Coverage.State,
			ObservedAt:    scope.ObservedAt,
		})
	}
	return list
}

// claims runs `claims` with the installations on stdin, as ext does, and
// holds the report to the rules.
func claims(t *testing.T, shell, adapter string, env []string, installations []row) ClaimsReport {
	t.Helper()
	script := filepath.Join(repoRoot(t), adapter, claimAdapters[adapter])
	args := []string{script, "claims"}
	if filepath.Base(shell) == "pwsh" {
		args = []string{"-NoProfile", "-NonInteractive", "-File", script + ".ps1", "claims"}
	} else if runtime.GOOS == "windows" {
		t.Skip("the POSIX adapters do not run on Windows")
	}
	input, err := json.Marshal(map[string]any{"version": 1, "installations": installations})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	command := exec.CommandContext(ctx, shell, args...)
	command.Env = env
	command.Stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("%s %s claims: %v\n%s", shell, adapter, err, stderr.String())
	}
	report, err := DecodeClaims(stdout.Bytes())
	if err != nil {
		t.Fatalf("%s %s claims: %v\n%.2000s", shell, adapter, err, stdout.String())
	}
	return report
}

func claimsByInstallation(report ClaimsReport) map[string]Claim {
	found := map[string]Claim{}
	for _, claim := range report.Claims {
		found[claim.Installation] = claim
	}
	return found
}

func keys(m map[string]Claim) string {
	list := make([]string, 0, len(m))
	for key := range m {
		list = append(list, key)
	}
	sort.Strings(list)
	return strings.Join(list, " ")
}

// claimRunners are the shells claims runs under: the POSIX shells, and
// PowerShell (the Windows entrypoint) where pwsh is installed.
func claimRunners() []string {
	list := shells()
	if path, err := exec.LookPath("pwsh"); err == nil {
		list = append(list, path)
	}
	return list
}

// The claims emitter is copied into every claiming adapter; the copies stay identical.
func TestClaimsEmitterCopiesMatch(t *testing.T) {
	for _, suffix := range []string{"", ".ps1"} {
		var first, firstName string
		for adapter, executable := range claimAdapters {
			data, err := os.ReadFile(filepath.Join(repoRoot(t), adapter, executable+suffix))
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			begin := strings.Index(text, "# BEGIN claims emitter")
			end := strings.Index(text, "# END claims emitter")
			if begin < 0 || end < begin {
				t.Fatalf("%s%s has no claims emitter block", executable, suffix)
			}
			if block := text[begin:end]; first == "" {
				first, firstName = block, executable+suffix
			} else if block != first {
				t.Errorf("the claims emitter in %s%s differs from the one in %s", executable, suffix, firstName)
			}
		}
	}
}

func TestManifestsDeclareClaims(t *testing.T) {
	for adapter := range claimAdapters {
		data, err := os.ReadFile(filepath.Join(repoRoot(t), adapter, "ext.json"))
		if err != nil {
			t.Fatal(err)
		}
		var manifest struct {
			Contracts []struct {
				Operations []struct {
					Name string `json:"name"`
				} `json:"operations"`
			} `json:"contracts"`
		}
		if err := json.Unmarshal(data, &manifest); err != nil {
			t.Fatal(err)
		}
		declares := false
		for _, contract := range manifest.Contracts {
			for _, operation := range contract.Operations {
				declares = declares || operation.Name == "claims"
			}
		}
		if !declares {
			t.Errorf("%s does not declare claims", adapter)
		}
	}
}

func TestAndroidClaimsNDKs(t *testing.T) {
	sdk := resolved(t, t.TempDir())
	sdk = filepath.Join(sdk, "Android SDK") // a root with a space in it
	write(t, filepath.Join(sdk, "ndk", "27.2.12479018", "source.properties"), "Pkg.Desc = Android NDK\nPkg.Revision = 27.2.12479018\n", 0o644)
	write(t, filepath.Join(sdk, "ndk", "28.0.13004108", "source.properties"), "Pkg.Revision = 28.0.13004108\n", 0o644)
	write(t, filepath.Join(sdk, "ndk", "29.0.1-rc1", "source.properties"), "Pkg.Revision = 29.0.1-rc1\n", 0o644)
	installations := []row{
		{Installation: Installation{ID: "ndk;27.2.12479018", Scope: sdk, Kind: "package", Package: "ndk;27.2.12479018", Version: "27.2.12479018"}, VertexID: "v-ndk27", Installer: "android", Root: sdk},
		{Installation: Installation{ID: "ndk;28.0.13004108", Scope: sdk, Kind: "package", Package: "ndk;28.0.13004108", Version: "28.0.13004108"}, VertexID: "v-ndk28", Installer: "android", Root: sdk},
		// A preview is not a numeric version, and is not claimed.
		{Installation: Installation{ID: "ndk;29.0.1-rc1", Scope: sdk, Kind: "package", Package: "ndk;29.0.1-rc1", Version: "29.0.1-rc1"}, VertexID: "v-ndk29", Installer: "android", Root: sdk},
		// An NDK the inventory lists but that is gone from the disk.
		{Installation: Installation{ID: "ndk;26.1.10909125", Scope: sdk, Kind: "package", Package: "ndk;26.1.10909125", Version: "26.1.10909125"}, VertexID: "v-ndk26", Installer: "android", Root: sdk},
		{Installation: Installation{ID: "platforms;android-35", Scope: sdk, Kind: "package", Package: "platforms;android-35", Version: "2"}, VertexID: "v-platform", Installer: "android", Root: sdk},
		// Another installer's installation is not android's to claim.
		{Installation: Installation{ID: "ndk;27.2.12479018", Scope: sdk, Kind: "package", Package: "ndk;27.2.12479018", Version: "27.2.12479018"}, VertexID: "v-other", Installer: "homebrew", Root: sdk},
	}
	for _, shell := range claimRunners() {
		report := claims(t, shell, "android", os.Environ(), installations)
		if report.Coverage.State != "complete" {
			t.Errorf("coverage %+v", report.Coverage)
		}
		found := claimsByInstallation(report)
		if got := keys(found); got != "v-ndk27 v-ndk28" {
			t.Fatalf("claims for %s", got)
		}
		ndk := found["v-ndk27"]
		if ndk.Capability != "android-ndk" || ndk.Version != "27.2.12479018" || ndk.ReportedVersion != "27.2.12479018" {
			t.Errorf("claim %+v", ndk)
		}
		if want := filepath.Join(sdk, "ndk", "27.2.12479018"); ndk.Binding.Env["ANDROID_NDK_ROOT"] != want || len(ndk.Binding.Path) != 0 || len(ndk.Binding.Programs) != 0 {
			t.Errorf("binding %+v, want ANDROID_NDK_ROOT %s", ndk.Binding, want)
		}
	}
}

// jdk writes a JDK home with a release file, java and javac.
func jdk(t *testing.T, home, version string) {
	t.Helper()
	write(t, filepath.Join(home, "release"), "IMPLEMENTOR=\"Test\"\nJAVA_VERSION=\""+version+"\"\n", 0o644)
	write(t, filepath.Join(home, "bin", "java"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(home, "bin", "javac"), "#!/bin/sh\n", 0o755)
}

func TestJvmClaimsJDKsOfAnyInstaller(t *testing.T) {
	base := resolved(t, t.TempDir())
	// A Homebrew keg: its bin/java is a link into the JDK home under libexec.
	keg := filepath.Join(base, "Cellar", "openjdk@17", "17.0.13")
	home17 := filepath.Join(keg, "libexec", "openjdk.jdk", "Contents", "Home")
	jdk(t, home17, "17.0.13")
	for _, tool := range []string{"java", "javac"} {
		if err := os.MkdirAll(filepath.Join(keg, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../libexec/openjdk.jdk/Contents/Home/bin/"+tool, filepath.Join(keg, "bin", tool)); err != nil {
			t.Fatal(err)
		}
	}
	// An old JDK with a 1.x version, listed by another installer.
	home8 := filepath.Join(base, "jdks", "temurin-8")
	jdk(t, home8, "1.8.0_392")
	// An early-access build is not claimed.
	homeEA := filepath.Join(base, "jdks", "jdk-24-ea")
	jdk(t, homeEA, "24-ea")
	// A JRE has no javac.
	jre := filepath.Join(base, "jre")
	write(t, filepath.Join(jre, "release"), "JAVA_VERSION=\"21.0.1\"\n", 0o644)
	write(t, filepath.Join(jre, "bin", "java"), "#!/bin/sh\n", 0o755)

	installations := []row{
		{Installation: Installation{ID: "formula/openjdk@17", Scope: base, Kind: "formula", Package: "openjdk@17", Version: "17.0.13",
			Programs: []string{filepath.Join(keg, "bin", "jar"), filepath.Join(keg, "bin", "java"), filepath.Join(keg, "bin", "javac")}},
			VertexID: "v-brew17", Installer: "homebrew", Root: base},
		{Installation: Installation{ID: "temurin-8", Scope: base, Kind: "jdk", Package: "temurin", Version: "8"},
			VertexID: "v-temurin8", Installer: "sdkman", Root: base},
		{Installation: Installation{ID: "jdk-24-ea", Scope: base, Kind: "jdk", Package: "jdk", Programs: []string{filepath.Join(homeEA, "bin", "java")}},
			VertexID: "v-ea", Installer: "sdkman", Root: base},
		{Installation: Installation{ID: "jre", Scope: base, Kind: "jre", Package: "jre", Programs: []string{filepath.Join(jre, "bin", "java")}},
			VertexID: "v-jre", Installer: "sdkman", Root: base},
		{Installation: Installation{ID: "formula/git", Scope: base, Kind: "formula", Package: "git", Programs: []string{filepath.Join(base, "bin", "git")}},
			VertexID: "v-git", Installer: "homebrew", Root: base},
	}
	installations[1].Programs = []string{filepath.Join(home8, "bin", "java"), filepath.Join(home8, "bin", "javac")}
	for _, shell := range claimRunners() {
		found := claimsByInstallation(claims(t, shell, "jvm", os.Environ(), installations))
		if got := keys(found); got != "v-brew17 v-temurin8" {
			t.Fatalf("claims for %s", got)
		}
		brew := found["v-brew17"]
		if brew.Capability != "jdk" || brew.Version != "17.0.13" || brew.Binding.Env["JAVA_HOME"] != home17 ||
			brew.Binding.Programs["javac"] != filepath.Join(home17, "bin", "javac") ||
			len(brew.Binding.Path) != 1 || brew.Binding.Path[0] != filepath.Join(home17, "bin") {
			t.Errorf("keg-only JDK claim %+v, want JAVA_HOME %s", brew, home17)
		}
		if old := found["v-temurin8"]; old.Version != "8.0.392" || old.ReportedVersion != "1.8.0_392" || old.Binding.Env["JAVA_HOME"] != home8 {
			t.Errorf("Java 8 claim %+v", old)
		}
	}
}

// An installation whose JSON escapes characters, as ext's writer does for
// ">" and non-ASCII text, is read back as the installer reported it.
func TestClaimsReadEscapedInput(t *testing.T) {
	base := resolved(t, t.TempDir())
	home := filepath.Join(base, "Jävä \"17\" <home>")
	jdk(t, home, "17.0.2")
	input := `{"version":1,"installations":[{"id":"x","scope":"s","kind":"jdk","package":"p",` +
		`"programs":["` + jsonEscapeAll(filepath.Join(home, "bin", "java")) + `"],` +
		`"attributes":{"note":"a\nb","nested":{"programs":["/not/this/bin/java"]}},` +
		`"vertex_id":"v\u002d1","installer":"t","root":"/"}]}`
	if runtime.GOOS == "windows" {
		t.Skip("the POSIX adapters do not run on Windows")
	}
	command := exec.Command("sh", filepath.Join(repoRoot(t), "jvm", "ctx-jvm"), "claims")
	command.Stdin = strings.NewReader(input)
	out, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	report, err := DecodeClaims(out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(report.Claims) != 1 || report.Claims[0].Installation != "v-1" || report.Claims[0].Binding.Env["JAVA_HOME"] != home {
		t.Fatalf("claims %+v, want JAVA_HOME %q", report.Claims, home)
	}
}

// jsonEscapeAll writes every non-ASCII rune of the Basic Multilingual Plane,
// and <, > and &, as \u escapes.
func jsonEscapeAll(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteString(`\` + string(r))
		case r > 0x7e || r == '<' || r == '>' || r == '&':
			b.WriteString(jsonRune(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func jsonRune(r rune) string {
	const digits = "0123456789abcdef"
	return `\u` + string([]byte{digits[r>>12&15], digits[r>>8&15], digits[r>>4&15], digits[r&15]})
}

func TestXcodeClaimsApplications(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("xcode claims nothing off a Mac")
	}
	apps := resolved(t, t.TempDir())
	for _, app := range []string{"Xcode-16.2.app", "Xcode-beta.app"} {
		write(t, filepath.Join(apps, app, "Contents", "Developer", "usr", "bin", "xcodebuild"), "#!/bin/sh\n", 0o755)
	}
	installations := []row{
		{Installation: Installation{ID: "xcode/Xcode-16.2.app", Scope: "/Applications", Kind: "application", Package: "com.apple.dt.Xcode", Version: "16.2"}, VertexID: "v-xcode", Installer: "xcode", Root: apps},
		// A beta whose version is not numeric is not claimed.
		{Installation: Installation{ID: "xcode/Xcode-beta.app", Scope: "/Applications", Kind: "application", Package: "com.apple.dt.Xcode", Version: "26.0 beta"}, VertexID: "v-beta", Installer: "xcode", Root: apps},
		// The Command Line Tools have no xcodebuild.
		{Installation: Installation{ID: "command-line-tools", Scope: "/Library/Developer/CommandLineTools", Kind: "toolchain", Package: "com.apple.pkg.CLTools_Executables", Version: "16.3"}, VertexID: "v-clt", Installer: "xcode", Root: "/Library/Developer/CommandLineTools"},
		// An Xcode the inventory lists but that is gone.
		{Installation: Installation{ID: "xcode/Xcode-15.app", Scope: "/Applications", Kind: "application", Package: "com.apple.dt.Xcode", Version: "15.4"}, VertexID: "v-gone", Installer: "xcode", Root: apps},
	}
	for _, shell := range shells() {
		found := claimsByInstallation(claims(t, shell, "xcode", os.Environ(), installations))
		if got := keys(found); got != "v-xcode" {
			t.Fatalf("claims for %s", got)
		}
		developer := filepath.Join(apps, "Xcode-16.2.app", "Contents", "Developer")
		if got := found["v-xcode"]; got.Capability != "xcode" || got.Version != "16.2" || got.Binding.Env["DEVELOPER_DIR"] != developer ||
			got.Binding.Programs["xcodebuild"] != filepath.Join(developer, "usr", "bin", "xcodebuild") {
			t.Errorf("claim %+v", got)
		}
	}
}

// The Windows entrypoint of xcode claims nothing: Xcode runs only on macOS.
func TestXcodePowerShellClaimsNothing(t *testing.T) {
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh is not installed")
	}
	report := claims(t, pwsh, "xcode", os.Environ(), nil)
	if report.Coverage != (Coverage{State: "unsupported", Reason: "unsupported"}) || len(report.Claims) != 0 {
		t.Fatalf("report %+v", report)
	}
}

func TestXcodeClaimsNothingOffAMac(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("on a Mac xcode claims")
	}
	report := claims(t, "sh", "xcode", os.Environ(), nil)
	if report.Coverage != (Coverage{State: "unsupported", Reason: "unsupported"}) || len(report.Claims) != 0 {
		t.Fatalf("report %+v", report)
	}
}

// On this machine: each installer's real inventory, passed on as ext would,
// is claimed with bindings that work.
func TestClaimsOfThisMachine(t *testing.T) {
	var all []row
	for _, installer := range []string{"homebrew", "android", "xcode"} {
		all = append(all, rows(t, installer, inventory(t, "sh", installer, os.Environ()))...)
	}
	for adapter := range claimAdapters {
		t.Run(adapter, func(t *testing.T) {
			report := claims(t, "sh", adapter, os.Environ(), all)
			for _, claim := range report.Claims {
				for name, path := range claim.Binding.Programs {
					if info, err := os.Stat(path); err != nil || info.Mode()&0o111 == 0 {
						t.Errorf("%s: program %s at %s is not an executable", claim.ID, name, path)
					}
				}
				for _, value := range claim.Binding.Env {
					if _, err := os.Stat(value); err != nil {
						t.Errorf("%s: %v", claim.ID, err)
					}
				}
				switch claim.Capability {
				case "jdk":
					out, _ := exec.Command(claim.Binding.Programs["javac"], "-version").CombinedOutput()
					if !strings.Contains(string(out), "javac "+claim.ReportedVersion) {
						t.Errorf("%s: javac says %q; the claim says %s", claim.ID, out, claim.ReportedVersion)
					}
				case "xcode":
					command := exec.Command("xcodebuild", "-version")
					command.Env = append(os.Environ(), "DEVELOPER_DIR="+claim.Binding.Env["DEVELOPER_DIR"])
					out, _ := command.CombinedOutput()
					if match := regexp.MustCompile(`(?m)^Xcode (\S+)\s*$`).FindStringSubmatch(string(out)); match == nil || match[1] != claim.Version {
						t.Errorf("%s: xcodebuild says %q; the claim says %s", claim.ID, out, claim.Version)
					}
				}
			}
			t.Logf("%s claims %d installations", adapter, len(report.Claims))
		})
	}
}
