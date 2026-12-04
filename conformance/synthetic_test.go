package conformance

// These tests run the adapters on directory trees built for them, to reach the
// contract's edges that a real machine seldom shows: a bound exceeded, a scope
// that cannot be read, and an installer that is not there.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// resolved is dir with its symbolic links resolved (on a Mac the temporary
// directory sits behind /var → /private/var).
func resolved(t *testing.T, dir string) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func packageXML(path, major, display string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<ns2:repository xmlns:ns2="http://schemas.android.com/repository/android/common/02"><license id="l" type="text">"terms" &amp; conditions</license>
<localPackage path="` + path + `" obsolete="false"><type-details/>
<revision>
  <major>` + major + `</major>
  <minor>0</minor>
</revision>
<display-name>` + display + `</display-name><dependencies><dependency path="x"><min-revision><major>99</major></min-revision></dependency></dependencies></localPackage>
</ns2:repository>
`
}

func TestAndroidSyntheticSDK(t *testing.T) {
	home := t.TempDir()
	sdk := resolved(t, t.TempDir())
	write(t, filepath.Join(sdk, "platforms", "android-35", "package.xml"), packageXML("platforms;android-35", "2", "Android SDK Platform 35"), 0o644)
	write(t, filepath.Join(sdk, "system-images", "android-35", "google_apis", "arm64-v8a", "package.xml"), packageXML("system-images;android-35;google_apis;arm64-v8a", "7", "Google APIs ARM 64 v8a System Image"), 0o644)
	// An NDK carries package.xml files of its own; they are part of it.
	write(t, filepath.Join(sdk, "ndk", "27.0.1", "package.xml"), packageXML("ndk;27.0.1", "27", "NDK"), 0o644)
	write(t, filepath.Join(sdk, "ndk", "27.0.1", "sources", "third_party", "package.xml"), packageXML("not-a-package", "1", "inner"), 0o644)
	write(t, filepath.Join(sdk, "ndk", "27.0.1", "ndk-build"), "#!/bin/sh\n", 0o755)
	// More programs than an installation may list.
	tools := filepath.Join(sdk, "build-tools", "35.0.0")
	write(t, filepath.Join(tools, "package.xml"), packageXML("build-tools;35.0.0", "35", "Build-Tools 35"), 0o644)
	for i := 0; i < MaxPrograms+10; i++ {
		write(t, filepath.Join(tools, "bin", fmt.Sprintf("tool%03d", i)), "#!/bin/sh\n", 0o755)
	}
	env := environment(map[string]string{"HOME": home, "ANDROID_HOME": sdk, "ANDROID_SDK_ROOT": ""})
	for _, shell := range shells() {
		report := inventory(t, shell, "android", env)
		scope, ok := scopeByID(report, sdk)
		if !ok || scope.Kind != "system" || scope.Location != sdk {
			t.Fatalf("scopes %+v", report.Scopes)
		}
		if scope.Coverage.State != "partial" {
			t.Errorf("an installation over the program bound leaves the scope %s, want partial", scope.Coverage.State)
		}
		listed := installationsIn(report, sdk)
		if got := sortedKeys(listed); strings.Join(got, " ") != "build-tools;35.0.0 ndk;27.0.1 platforms;android-35 system-images;android-35;google_apis;arm64-v8a" {
			t.Errorf("packages %v", got)
		}
		if got := listed["platforms;android-35"]; got.Version != "2.0" || attributes(t, got)["display_name"] != "Android SDK Platform 35" || attributes(t, got)["obsolete"] != false {
			t.Errorf("platform %+v %s", got, got.Attributes)
		}
		if got := listed["build-tools;35.0.0"]; len(got.Programs) != MaxPrograms {
			t.Errorf("build-tools lists %d programs", len(got.Programs))
		}
		if got := listed["ndk;27.0.1"]; len(got.Programs) != 1 || got.Programs[0] != filepath.Join(sdk, "ndk", "27.0.1", "ndk-build") {
			t.Errorf("ndk programs %v", got.Programs)
		}
	}
}

func TestAndroidWithoutSDK(t *testing.T) {
	env := environment(map[string]string{"HOME": t.TempDir(), "ANDROID_HOME": "", "ANDROID_SDK_ROOT": ""})
	report := inventory(t, "sh", "android", env)
	if len(report.Scopes) != 1 || report.Scopes[0].Coverage != (Coverage{State: "unsupported", Reason: "tool_missing"}) || len(report.Installations) != 0 {
		t.Fatalf("report %+v", report)
	}
}

func TestUnreadableScopesArePermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	sdk := resolved(t, t.TempDir())
	write(t, filepath.Join(sdk, "platforms", "android-35", "package.xml"), packageXML("platforms;android-35", "2", "Platform"), 0o644)
	nvm := resolved(t, t.TempDir())
	write(t, filepath.Join(nvm, "versions", "node", "v20.0.0", "bin", "node"), "#!/bin/sh\n", 0o755)
	for _, dir := range []string{sdk, filepath.Join(nvm, "versions", "node")} {
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o755)
	}
	for adapter, env := range map[string][]string{
		"android": environment(map[string]string{"HOME": t.TempDir(), "ANDROID_HOME": sdk, "ANDROID_SDK_ROOT": ""}),
		"nvm":     environment(map[string]string{"NVM_DIR": nvm}),
	} {
		report := inventory(t, "sh", adapter, env)
		if len(report.Scopes) != 1 || report.Scopes[0].Coverage != (Coverage{State: "permission-denied", Reason: "permission"}) || len(report.Installations) != 0 {
			t.Errorf("%s: report %+v", adapter, report)
		}
	}
}

func TestNvmSynthetic(t *testing.T) {
	nvm := resolved(t, t.TempDir())
	version := filepath.Join(nvm, "versions", "node", "v22.11.0")
	write(t, filepath.Join(version, "bin", "node"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(nvm, "versions", "node", "v20.18.0", "bin", "node"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(nvm, "alias", "default"), "v22.11.0\n", 0o644)
	modules := filepath.Join(version, "lib", "node_modules")
	write(t, filepath.Join(modules, "npm", "package.json"), "{\n  \"name\": \"npm\",\n  \"version\": \"10.9.0\",\n  \"dependencies\": {\"x\": {\"version\": \"0\"}}\n}\n", 0o644)
	write(t, filepath.Join(modules, "npm", "bin", "npm-cli.js"), "", 0o755)
	write(t, filepath.Join(modules, "@scope", "tool", "package.json"), `{"name":"@scope/tool","version":"1.2.3"}`, 0o644)
	write(t, filepath.Join(modules, "@scope", "tool", "cli.js"), "", 0o755)
	for link, target := range map[string]string{"npm": "../lib/node_modules/npm/bin/npm-cli.js", "tool": "../lib/node_modules/@scope/tool/cli.js"} {
		if err := os.Symlink(target, filepath.Join(version, "bin", link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, shell := range shells() {
		report := inventory(t, shell, "nvm", environment(map[string]string{"NVM_DIR": nvm}))
		runtimes := installationsIn(report, nvm)
		if got := sortedKeys(runtimes); strings.Join(got, " ") != "node/20.18.0 node/22.11.0" {
			t.Fatalf("runtimes %v", got)
		}
		current := runtimes["node/22.11.0"]
		if attributes(t, current)["default"] != true || attributes(t, runtimes["node/20.18.0"])["default"] != false {
			t.Errorf("default %s %s", current.Attributes, runtimes["node/20.18.0"].Attributes)
		}
		if strings.Join(current.Programs, " ") != filepath.Join(version, "bin", "node") {
			t.Errorf("node programs %v", current.Programs)
		}
		scope, ok := scopeByID(report, modules)
		if !ok || scope.Kind != "environment" || scope.Coverage.State != "complete" {
			t.Fatalf("scopes %+v", report.Scopes)
		}
		globals := installationsIn(report, modules)
		if got := globals["npm"]; got.Version != "10.9.0" || strings.Join(got.Programs, " ") != filepath.Join(version, "bin", "npm") {
			t.Errorf("npm %+v", got)
		}
		if got := globals["@scope/tool"]; got.Version != "1.2.3" || strings.Join(got.Programs, " ") != filepath.Join(version, "bin", "tool") {
			t.Errorf("@scope/tool %+v", got)
		}
	}
}

func TestNvmWithoutNvm(t *testing.T) {
	report := inventory(t, "sh", "nvm", environment(map[string]string{"NVM_DIR": filepath.Join(t.TempDir(), "missing")}))
	if len(report.Scopes) != 1 || report.Scopes[0].Coverage != (Coverage{State: "unsupported", Reason: "tool_missing"}) {
		t.Fatalf("report %+v", report)
	}
}

func TestPythonVirtualEnvironment(t *testing.T) {
	venv := resolved(t, t.TempDir())
	site := filepath.Join(venv, "lib", "python3.12", "site-packages")
	write(t, filepath.Join(venv, "pyvenv.cfg"), "home = /usr/bin\n", 0o644)
	dist := filepath.Join(site, "Foo_Bar-1.0.dist-info")
	write(t, filepath.Join(dist, "METADATA"), "Metadata-Version: 2.1\nName: Foo_Bar\nVersion: 1.0\n\nVersion: not this\n", 0o644)
	write(t, filepath.Join(dist, "REQUESTED"), "", 0o644)
	write(t, filepath.Join(dist, "INSTALLER"), "uv\n", 0o644)
	write(t, filepath.Join(dist, "RECORD"), "foo_bar/__init__.py,sha256=x,1\n../../../bin/foo-bar,sha256=y,2\nFoo_Bar-1.0.dist-info/RECORD,,\n", 0o644)
	other := filepath.Join(site, "other-2.0.dist-info")
	write(t, filepath.Join(other, "METADATA"), "Name: other\nVersion: 2.0\n", 0o644)
	egg := filepath.Join(site, "old_thing-0.5-py3.12.egg-info")
	write(t, filepath.Join(egg, "PKG-INFO"), "Metadata-Version: 1.0\nName: old-thing\nVersion: 0.5\n", 0o644)
	write(t, filepath.Join(egg, "installed-files.txt"), "../old_thing/__init__.py\n../../../../bin/old\n", 0o644)
	for _, shell := range shells() {
		report := inventory(t, shell, "python", environment(map[string]string{"VIRTUAL_ENV": venv}))
		scope, ok := scopeByID(report, venv)
		if !ok || scope.Kind != "environment" || scope.Coverage.State != "complete" {
			t.Fatalf("scopes %+v", report.Scopes)
		}
		listed := installationsIn(report, venv)
		if got := sortedKeys(listed); strings.Join(got, " ") != "foo-bar old-thing other" {
			t.Fatalf("distributions %v", got)
		}
		foo := listed["foo-bar"]
		if foo.Package != "Foo_Bar" || foo.Version != "1.0" || foo.Provenance == nil || foo.Provenance.Requested == nil || !*foo.Provenance.Requested {
			t.Errorf("foo-bar %+v", foo)
		}
		if attributes(t, foo)["installer"] != "uv" || strings.Join(foo.Programs, " ") != filepath.Join(venv, "bin", "foo-bar") {
			t.Errorf("foo-bar %s %v", foo.Attributes, foo.Programs)
		}
		if other := listed["other"]; other.Provenance == nil || other.Provenance.Requested == nil || *other.Provenance.Requested {
			t.Errorf("other %+v", other)
		}
		if old := listed["old-thing"]; old.Version != "0.5" || old.Provenance != nil || strings.Join(old.Programs, " ") != filepath.Join(venv, "bin", "old") {
			t.Errorf("old-thing %+v", old)
		}
	}
}
