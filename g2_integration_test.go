package arrans_overlay_workflow_builder

import (
	"archive/tar"
	"compress/gzip"
	"debug/buildinfo"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// CI resolves the latest published release once and passes that tag here.
var g2ReleaseVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func verifyG2Available(t *testing.T) string {
	t.Helper()
	inCI := os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") == "true"
	expectedVersion := os.Getenv("G2_EXPECTED_VERSION")
	if inCI {
		require.Regexp(t, g2ReleaseVersion, expectedVersion, "CI must provide the latest published G2 release tag")
	}
	g2Path, err := exec.LookPath("g2")
	if err != nil {
		if inCI {
			t.Fatalf("required real g2 %s executable missing: %v", expectedVersion, err)
		}
		t.Skip("optional local real-g2 integration skipped: install a released g2 executable (CI requires it)")
	}
	info, err := buildinfo.ReadFile(g2Path)
	require.NoError(t, err, "read g2 executable build metadata")
	require.NoError(t, validateG2BuildInfo(info, expectedVersion), "real-g2 dependency must be a version-stamped release")
	t.Logf("Running real g2 tests against version %s (path: %s)", info.Main.Version, g2Path)
	return g2Path
}

// The released Go executable carries module build metadata and a version
// linker stamp. Official releases may append +dirty to the module version.
func validateG2BuildInfo(info *debug.BuildInfo, expectedVersion string) error {
	version := strings.TrimSuffix(info.Main.Version, "+dirty")
	if info.Path != "github.com/arran4/g2/cmd/g2" || info.Main.Path != "github.com/arran4/g2" ||
		!g2ReleaseVersion.MatchString(version) || info.Main.Replace != nil {
		return fmt.Errorf("expected released g2; executable is %s (%s %s)", info.Path, info.Main.Path, info.Main.Version)
	}
	if expectedVersion != "" && version != expectedVersion {
		return fmt.Errorf("expected g2 %s, got %s", expectedVersion, info.Main.Version)
	}
	for _, setting := range info.Settings {
		if setting.Key != "-ldflags" {
			continue
		}
		fields := strings.Fields(setting.Value)
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] == "-X" && fields[i+1] == "main.version="+strings.TrimPrefix(version, "v") {
				return nil
			}
		}
	}
	return fmt.Errorf("g2 %s is not a version-stamped release executable", version)
}

func TestReleasedG2BuildInfo(t *testing.T) {
	const expectedVersion = "v1.2.3"
	for _, version := range []string{expectedVersion, expectedVersion + "+dirty", "(devel)", "v1.2.2", "v1.2.30", "v1.2.3-rc.1"} {
		t.Run(version, func(t *testing.T) {
			info := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "-ldflags", Value: "-s -w -X main.version=1.2.3"}}, Path: "github.com/arran4/g2/cmd/g2", Main: debug.Module{Path: "github.com/arran4/g2", Version: version}}
			err := validateG2BuildInfo(info, expectedVersion)
			if version == expectedVersion || version == expectedVersion+"+dirty" {
				require.NoError(t, err)
				require.NoError(t, validateG2BuildInfo(info, ""))
			} else {
				require.Error(t, err)
				require.Error(t, validateG2BuildInfo(info, ""))
			}
		})
	}
	otherRelease := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "-ldflags", Value: "-X main.version=2.0.0"}}, Path: "github.com/arran4/g2/cmd/g2", Main: debug.Module{Path: "github.com/arran4/g2", Version: "v2.0.0"}}
	require.NoError(t, validateG2BuildInfo(otherRelease, ""))
	require.Error(t, validateG2BuildInfo(otherRelease, expectedVersion))
	otherRelease.Main.Replace = &debug.Module{Path: "./local"}
	require.Error(t, validateG2BuildInfo(otherRelease, ""))
	require.Error(t, validateG2BuildInfo(&debug.BuildInfo{Path: "github.com/arran4/g2/cmd/g2", Main: debug.Module{Path: "github.com/arran4/g2", Version: expectedVersion}}, expectedVersion))
	require.Error(t, validateG2BuildInfo(&debug.BuildInfo{Main: debug.Module{Version: expectedVersion}}, expectedVersion))
}

func setupHermeticG2Overlay(t *testing.T) (string, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "g2_overlay_test_*")
	require.NoError(t, err)

	cleanup := func() {
		_ = os.RemoveAll(tempDir)
	}

	// Create profiles
	profilesDir := filepath.Join(tempDir, "profiles")
	require.NoError(t, os.MkdirAll(profilesDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "repo_name"), []byte("test-overlay\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "eapi"), []byte("8\n"), 0644))

	categories := []string{"app-admin", "app-misc", "app-text", "net-im", "www-misc"}
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "categories"), []byte(strings.Join(categories, "\n")+"\n"), 0644))

	// Pre-create category directories so g2 cache generate can read them
	for _, cat := range categories {
		require.NoError(t, os.MkdirAll(filepath.Join(tempDir, cat), 0755))
	}

	// Create metadata
	metadataDir := filepath.Join(tempDir, "metadata")
	require.NoError(t, os.MkdirAll(metadataDir, 0755))
	layoutConf := "masters =\ncache-formats = md5-dict\nthin-manifests = true\n"
	require.NoError(t, os.WriteFile(filepath.Join(metadataDir, "layout.conf"), []byte(layoutConf), 0644))

	// Create licenses
	licensesDir := filepath.Join(tempDir, "licenses")
	require.NoError(t, os.MkdirAll(licensesDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(licensesDir, "MIT"), []byte("MIT License\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(licensesDir, "AGPL-3"), []byte("AGPL-3 License\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(licensesDir, "Apache-2.0"), []byte("Apache-2.0 License\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(licensesDir, "Proprietary"), []byte("Proprietary License\n"), 0644))

	// Create dummy eclasses needed by cmake/xdg
	eclassDir := filepath.Join(tempDir, "eclass")
	require.NoError(t, os.MkdirAll(eclassDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(eclassDir, "cmake.eclass"), []byte("# cmake eclass stub\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(eclassDir, "xdg.eclass"), []byte("# xdg eclass stub\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(eclassDir, "xdg-utils.eclass"), []byte("# xdg-utils eclass stub\n"), 0644))

	return tempDir, cleanup
}

func createTarGzFixture(t *testing.T, filenames []string) []byte {
	t.Helper()
	var buf strings.Builder
	gzWriter := gzip.NewWriter(&buf)
	tarWriter := tar.NewWriter(gzWriter)

	for _, fname := range filenames {
		content := fmt.Sprintf("#!/bin/sh\necho 'running %s'\n", fname)
		hdr := &tar.Header{
			Name: fname,
			Mode: 0755,
			Size: int64(len(content)),
		}
		require.NoError(t, tarWriter.WriteHeader(hdr))
		_, err := tarWriter.Write([]byte(content))
		require.NoError(t, err)
	}

	require.NoError(t, tarWriter.Close())
	require.NoError(t, gzWriter.Close())
	return []byte(buf.String())
}

func resolveWorkflowEnv(script string, workflow map[string]any) string {
	if topEnv, ok := workflow["env"].(map[string]any); ok {
		for k, v := range topEnv {
			if s, ok := v.(string); ok {
				script = strings.ReplaceAll(script, fmt.Sprintf("${{ env.%s }}", k), s)
			}
		}
	}
	script = strings.ReplaceAll(script, "${{secrets.GITHUB_TOKEN}}", "test-token")
	script = strings.ReplaceAll(script, "${{ github.server_url }}", "https://github.com")
	script = strings.ReplaceAll(script, "${{ github.repository }}", "test/test")
	script = strings.ReplaceAll(script, "${{ github.sha }}", "123456")
	script = strings.ReplaceAll(script, "${{ github.ref }}", "refs/heads/main")
	return script
}

// TestRealG2_GithubBinary tests end-to-end ebuild generation and validation
// with real g2 for a multi-architecture Github Binary release.
func TestRealG2_GithubBinary(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	// Start fixture server serving controlled release tarballs
	tarDataAmd64 := createTarGzFixture(t, []string{"mytool", "README.md", "LICENSE"})
	tarDataArm64 := createTarGzFixture(t, []string{"mytool", "README.md", "LICENSE"})
	tarData386 := createTarGzFixture(t, []string{"mytool", "README.md", "LICENSE"})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (strings.Contains(r.URL.Path, "3.0.0") && strings.Contains(r.URL.Path, "amd64")) ||
			(strings.Contains(r.URL.Path, "4.0.0") && strings.Contains(r.URL.Path, "arm64")) ||
			strings.Contains(r.URL.Path, "5.0.0") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		switch {
		case strings.Contains(r.URL.Path, "amd64"):
			_, _ = w.Write(tarDataAmd64)
		case strings.Contains(r.URL.Path, "arm64"):
			_, _ = w.Write(tarDataArm64)
		default:
			_, _ = w.Write(tarData386)
		}
	}))
	defer server.Close()

	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/myorg/mytool
EbuildName mytool-bin
Category app-admin
Description Fast developer utility tool
Homepage https://myorg.github.io/mytool
License MIT
Binary amd64=>mytool-${TAG}-linux-amd64.tar.gz > mytool > mytool
Binary arm64=>mytool_${VERSION}_linux_arm64.tar.gz > mytool > mytool
Binary x86=>mytool_${VERSION}_linux_386.tar.gz > mytool > mytool
Document amd64=>mytool-${TAG}-linux-amd64.tar.gz > README.md > README.md
Document amd64=>mytool-${TAG}-linux-amd64.tar.gz > LICENSE > LICENSE
Document x86=>mytool_${VERSION}_linux_386.tar.gz > README.md > README.md
Symlink mytool => mytool-alias
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-admin-mytool-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var processScript string
	var stepEnv map[string]any
	for _, s := range steps {
		step := s.(map[string]any)
		if step["name"] == "Process each release" {
			processScript = step["run"].(string)
			if envVal, ok := step["env"].(map[string]any); ok {
				stepEnv = envVal
			}
			break
		}
	}
	require.NotEmpty(t, processScript)

	// Mock gh to return a controlled release tag v1.0.0
	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v1.0.0'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	resolvedScript := resolveWorkflowEnv(processScript, workflow)
	// Direct release asset downloads to our local test server
	resolvedScript = strings.ReplaceAll(resolvedScript, "https://github.com/myorg/mytool/releases/download/${tag}/", server.URL+"/")

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=mytool-bin\nPV=1.0.0\nset -euo pipefail\n"+resolvedScript)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	for k, v := range stepEnv {
		if s, ok := v.(string); ok {
			cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
		}
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "Process each release failed: %s", string(out))

	// Verify emitted ebuild exists
	pkgDir := filepath.Join(overlayDir, "app-admin", "mytool-bin")
	ebuildPath := filepath.Join(pkgDir, "mytool-bin-1.0.0.ebuild")
	ebuildBytes, err := os.ReadFile(ebuildPath)
	require.NoError(t, err, "generated ebuild must exist")
	ebuildContent := string(ebuildBytes)

	// 1. Check Bash syntax and literal variables
	require.Contains(t, ebuildContent, `KEYWORDS="~amd64 ~arm64 ~x86"`)
	require.Equal(t, 1, strings.Count(ebuildContent, "KEYWORDS="), "KEYWORDS must be assigned once")
	require.True(t, strings.HasPrefix(ebuildContent, "# SPDX-License-Identifier: MIT\n"), "default source-header policy")
	require.NotContains(t, ebuildContent, `KEYWORDS=""`)
	require.NotContains(t, ebuildContent, `KEYWORDS+=`)
	require.Contains(t, ebuildContent, `LICENSE+="MIT"`)
	require.Contains(t, ebuildContent, `SRC_URI=`)
	require.Contains(t, ebuildContent, "${P}")
	require.Contains(t, ebuildContent, "${DISTDIR}")
	require.Contains(t, ebuildContent, "${WORKDIR}")
	require.Contains(t, ebuildContent, `dosym "mytool-alias" "mytool"`)

	// 2. Run real g2 cache generate
	cacheCmd := exec.Command("g2", "cache", "generate", "-repo", overlayDir, "app-admin/mytool-bin")
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "real g2 cache generate must succeed: %s", string(cacheOut))

	// 3. Inspect generated md5-cache record
	md5CachePath := filepath.Join(overlayDir, "metadata", "md5-cache", "app-admin", "mytool-bin-1.0.0")
	cacheBytes, err := os.ReadFile(md5CachePath)
	require.NoError(t, err, "md5-cache record must exist")
	cacheContent := string(cacheBytes)

	require.Contains(t, cacheContent, "EAPI=8")
	require.Contains(t, cacheContent, "KEYWORDS=~amd64 ~arm64 ~x86")
	require.Contains(t, cacheContent, "LICENSE=MIT")
	require.Contains(t, cacheContent, "SLOT=0")
	require.Contains(t, cacheContent, "_md5_=")

	// Ensure SRC_URI is on a single physical line in md5-cache
	for _, line := range strings.Split(cacheContent, "\n") {
		if strings.HasPrefix(line, "SRC_URI=") {
			require.NotContains(t, line, "\r")
			require.Contains(t, line, "amd64?")
			require.Contains(t, line, "arm64?")
			require.Contains(t, line, "x86?")
			require.Contains(t, line, "-> mytool-bin-1.0.0-mytool-v1.0.0-linux-amd64.tar.gz")
			require.Contains(t, line, "-> mytool-bin-1.0.0-mytool_1.0.0_linux_arm64.tar.gz")
			require.Contains(t, line, "-> mytool-bin-1.0.0-mytool_1.0.0_linux_386.tar.gz")
		}
	}

	verifyGeneratedG2Metadata(t, overlayDir, ebuildPath)

	// 4. Verify Manifest DIST entries match
	manifestPath := filepath.Join(pkgDir, "Manifest")
	manifestBytes, err := os.ReadFile(manifestPath)
	require.NoError(t, err, "Manifest must exist")
	manifestContent := string(manifestBytes)
	require.Contains(t, manifestContent, "DIST mytool-bin-1.0.0-mytool-v1.0.0-linux-amd64.tar.gz")
	require.Contains(t, manifestContent, "DIST mytool-bin-1.0.0-mytool_1.0.0_linux_arm64.tar.gz")
	require.Contains(t, manifestContent, "DIST mytool-bin-1.0.0-mytool_1.0.0_linux_386.tar.gz")

	// 5. Run real g2 lint with overlay policy
	lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", overlayDir, "app-admin/mytool-bin")
	lintOut, err := lintCmd.CombinedOutput()
	lintStr := string(lintOut)
	require.NoError(t, err, "real g2 lint must pass cleanly without errors: %s", lintStr)
	require.NotContains(t, lintStr, "[Error]")

	// The actual generated release loop must preserve prior versions and their
	// DIST ownership, skip an unchanged recipe, and never leave a partially
	// downloaded Manifest behind when a new asset is unavailable.
	runReleaseLoop := func(tags, description, expectedFailure string) string {
		t.Helper()
		require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\nprintf '%s\\n' "+tags+"\n"), 0755))
		require.NoError(t, os.WriteFile(githubOutput, nil, 0644))
		cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+resolvedScript)
		cmd.Dir = overlayDir
		cmd.Env = append(os.Environ(), "RUNNER_TEMP="+overlayDir, "GITHUB_OUTPUT="+githubOutput, "GITHUB_ENV="+githubEnv)
		for k, v := range stepEnv {
			if k == "DESCRIPTION" {
				cmd.Env = append(cmd.Env, "DESCRIPTION="+description)
				continue
			}
			if s, ok := v.(string); ok {
				cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
		out, err := cmd.CombinedOutput()
		if expectedFailure != "" {
			require.Error(t, err, "release loop unexpectedly green: %s", out)
			require.Contains(t, string(out), expectedFailure)
		} else {
			require.NoError(t, err, "release loop: %s", out)
		}
		bytes, err := os.ReadFile(githubOutput)
		require.NoError(t, err)
		return string(bytes)
	}
	require.Equal(t, "generated_tag=v2.0.0_rc1\ngenerated_tag=v2.0.0\n", runReleaseLoop("v2.0.0_rc1 v2.0.0", "Fast developer utility tool", ""))
	before, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.Equal(t, 9, strings.Count(string(before), "DIST "))
	require.FileExists(t, filepath.Join(pkgDir, "mytool-bin-2.0.0_rc1.ebuild"))
	require.FileExists(t, filepath.Join(pkgDir, "mytool-bin-2.0.0.ebuild"))
	require.Empty(t, runReleaseLoop("v2.0.0_rc1 v2.0.0", "Fast developer utility tool", ""))
	require.Equal(t, "generated_tag=v2.0.0\n", runReleaseLoop("v2.0.0", "Changed developer description", ""))
	require.FileExists(t, filepath.Join(pkgDir, "mytool-bin-2.0.0-r1.ebuild"))
	after, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.Equal(t, before, after)
	// An unchanged revision can still repair a missing Manifest record. Only
	// G2's overall unchanged status (not revision action) means no publication.
	lines := strings.Split(string(after), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "DIST mytool-bin-2.0.0-mytool-v2.0.0-linux-amd64.tar.gz ") {
			lines = append(lines[:i], lines[i+1:]...)
			break
		}
	}
	require.NoError(t, os.WriteFile(manifestPath, []byte(strings.Join(lines, "\n")), 0644))
	require.Equal(t, "generated_tag=v2.0.0\n", runReleaseLoop("v2.0.0", "Changed developer description", ""))
	repaired, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.Equal(t, before, repaired)
	packageBefore := snapshotGeneratedPackage(t, pkgDir)
	for _, tags := range []string{"v3.0.0", "v4.0.0", "v5.0.0", "v6.0.0_rc1 v5.0.0"} {
		require.Empty(t, runReleaseLoop(tags, "Changed developer description", "FAILED_RELEASE_ASSET:"))
		require.Equal(t, packageBefore, snapshotGeneratedPackage(t, pkgDir))
	}
	// A package-specific validation error must fail closed without losing prior work.
	validLicense := stepEnv["LICENSE"]
	stepEnv["LICENSE"] = ""
	require.Empty(t, runReleaseLoop("v6.0.0", "Changed developer description", "does not specify LICENSE"))
	stepEnv["LICENSE"] = validLicense
	require.Equal(t, packageBefore, snapshotGeneratedPackage(t, pkgDir))
	// G2 scopes candidate validation to the selected package; unrelated NEWS must not block it.
	newsDir := filepath.Join(overlayDir, "metadata", "news", "2026-01-01-long-title")
	require.NoError(t, os.MkdirAll(newsDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(newsDir, "2026-01-01-long-title.en.txt"), []byte("Title: This Title Is Much Longer Than Fifty Characters So It Should Fail\nAuthor: Test User <test@example.org>\nPosted: 2026-01-01\nRevision: 1\nNews-Item-Format: 2.0\n\nThis is the body.\n"), 0644))
	require.Equal(t, "generated_tag=v6.0.0\n", runReleaseLoop("v6.0.0", "Changed developer description", ""))
	require.FileExists(t, filepath.Join(pkgDir, "mytool-bin-6.0.0.ebuild"))
	require.NoError(t, os.RemoveAll(newsDir))
	packageBefore = snapshotGeneratedPackage(t, pkgDir)
	before, err = os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.Empty(t, runReleaseLoop("nightly vnot-a-version", "Changed developer description", ""))
	require.Equal(t, packageBefore, snapshotGeneratedPackage(t, pkgDir))
	missing, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.Equal(t, before, missing)
	require.NoFileExists(t, filepath.Join(pkgDir, "mytool-bin-3.0.0.ebuild"))
}

func snapshotGeneratedPackage(t *testing.T, dir string) map[string]string {
	t.Helper()
	result := make(map[string]string)
	require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil {
			result[path] = string(data)
		}
		return err
	}))
	return result
}

// TestRealG2_WebBinary tests ebuild generation and validation with real g2
// for a Web Binary release using TagsCommand.
func TestRealG2_WebBinary(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	tarData := createTarGzFixture(t, []string{"webtool"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "2.2.0") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(tarData)
	}))
	defer server.Close()

	configString := fmt.Sprintf(`Type Web Binary
DownloadBaseUrl %s/
TagsCommand echo "2.1.0"
EbuildName webtool-bin
Category app-admin
Description Web Binary tool
Homepage https://example.org/webtool
License Apache-2.0
Binary amd64=>webtool-${VERSION}-linux-x86_64.tar.gz > webtool > webtool
`, server.URL)

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-admin-webtool-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var processScript string
	var stepEnv map[string]any
	for _, s := range steps {
		step := s.(map[string]any)
		if step["name"] == "Process each release" {
			processScript = step["run"].(string)
			if envVal, ok := step["env"].(map[string]any); ok {
				stepEnv = envVal
			}
			break
		}
	}
	require.NotEmpty(t, processScript)

	resolvedScript := resolveWorkflowEnv(processScript, workflow)

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	cmd := exec.Command("bash", "-c", "P=webtool-bin\nPV=2.1.0\nset -euo pipefail\n"+resolvedScript)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	for k, v := range stepEnv {
		if s, ok := v.(string); ok {
			cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
		}
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "Web Binary process failed: %s", string(out))

	// Verify ebuild created
	pkgDir := filepath.Join(overlayDir, "app-admin", "webtool-bin")
	ebuildPath := filepath.Join(pkgDir, "webtool-bin-2.1.0.ebuild")
	ebuildBytes, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)
	ebuildContent := string(ebuildBytes)

	require.Contains(t, ebuildContent, `KEYWORDS="~amd64"`)
	require.Contains(t, ebuildContent, `LICENSE+="Apache-2.0"`)

	// Real g2 cache generate
	cacheCmd := exec.Command("g2", "cache", "generate", "-repo", overlayDir, "app-admin/webtool-bin")
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "real g2 cache generate failed: %s", string(cacheOut))

	verifyGeneratedG2Metadata(t, overlayDir, ebuildPath)

	// Real g2 lint
	lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", overlayDir, "app-admin/webtool-bin")
	lintOut, err := lintCmd.CombinedOutput()
	lintStr := string(lintOut)
	require.NoError(t, err, "real g2 lint must pass cleanly: %s", lintStr)
	require.NotContains(t, lintStr, "[Error]")
	verifyFailedReleaseRestores(t, pkgDir, githubOutput, cmd, strings.ReplaceAll(cmd.Args[2], "2.1.0", "2.2.0"))
}

// TestRealG2_GithubAppImage tests ebuild generation and validation with real g2
// for a Github AppImage release.
func TestRealG2_GithubAppImage(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	// Fixture server for AppImage download
	appImageData := []byte("#!/bin/sh\necho 'AppImage mock'\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "v1.6.0") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(appImageData)
	}))
	defer server.Close()

	configString := `Type Github AppImage Release
GithubProjectUrl https://github.com/myorg/myapp
EbuildName myapp-appimage
Category app-misc
Description Desktop AppImage Application
Homepage https://myorg.github.io/myapp
License AGPL-3
Binary amd64=>myapp-${TAG}-x86_64.AppImage > myapp.AppImage
DesktopFile myapp.desktop
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-misc-myapp-appimage-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var processScript string
	var stepEnv map[string]any
	for _, s := range steps {
		step := s.(map[string]any)
		if step["name"] == "Process each release" {
			processScript = step["run"].(string)
			if envVal, ok := step["env"].(map[string]any); ok {
				stepEnv = envVal
			}
			break
		}
	}
	require.NotEmpty(t, processScript)

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v1.5.0'\n"), 0755))

	resolvedScript := resolveWorkflowEnv(processScript, workflow)
	// Direct release asset downloads to our local test server
	resolvedScript = strings.ReplaceAll(resolvedScript, "https://github.com/myorg/myapp/releases/download/${tag}/", server.URL+"/")

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=myapp-appimage\nPV=1.5.0\nset -euo pipefail\n"+resolvedScript)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	for k, v := range stepEnv {
		if s, ok := v.(string); ok {
			cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
		}
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "AppImage process failed: %s", string(out))

	// Verify ebuild
	pkgDir := filepath.Join(overlayDir, "app-misc", "myapp-appimage")
	ebuildPath := filepath.Join(pkgDir, "myapp-appimage-1.5.0.ebuild")
	ebuildBytes, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)
	ebuildContent := string(ebuildBytes)

	require.Contains(t, ebuildContent, `KEYWORDS="~amd64"`)
	require.Contains(t, ebuildContent, `LICENSE+="AGPL-3"`)

	// Real g2 cache generate
	cacheCmd := exec.Command("g2", "cache", "generate", "-repo", overlayDir, "app-misc/myapp-appimage")
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "real g2 cache generate failed: %s", string(cacheOut))

	verifyGeneratedG2Metadata(t, overlayDir, ebuildPath)

	// Real g2 lint
	lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", overlayDir, "app-misc/myapp-appimage")
	lintOut, err := lintCmd.CombinedOutput()
	lintStr := string(lintOut)
	require.NoError(t, err, "real g2 lint must pass: %s", lintStr)
	require.NotContains(t, lintStr, "[Error]")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v1.6.0'\n"), 0755))
	verifyFailedReleaseRestores(t, pkgDir, githubOutput, cmd, cmd.Args[2])
}

// TestRealG2_GithubCmake tests ebuild generation and validation with real g2
// for a Github CMake release with dependencies.
func TestRealG2_GithubCmake(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	tarData := createTarGzFixture(t, []string{"CMakeLists.txt"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "v3.1.0") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(tarData)
	}))
	defer server.Close()

	configString := `Type Github Cmake Release
GithubProjectUrl https://github.com/myorg/cmaketool
EbuildName cmaketool
Category app-admin
Description CMake build tool
Homepage https://myorg.github.io/cmaketool
License Apache-2.0
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-admin-cmaketool-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var processScript string
	var stepEnv map[string]any
	for _, s := range steps {
		step := s.(map[string]any)
		if step["name"] == "Process each release" {
			processScript = step["run"].(string)
			if envVal, ok := step["env"].(map[string]any); ok {
				stepEnv = envVal
			}
			break
		}
	}
	require.NotEmpty(t, processScript)

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v3.0.0'\n"), 0755))

	// Mock curl for CMakeLists inspection returning basic CMake
	curlMock := filepath.Join(binDir, "curl")
	require.NoError(t, os.WriteFile(curlMock, []byte("#!/bin/sh\necho 'find_package(Qt6 REQUIRED)'\n"), 0755))

	resolvedScript := resolveWorkflowEnv(processScript, workflow)
	// Point archive download in g2 manifest upsert to local fixture server
	resolvedScript = strings.ReplaceAll(resolvedScript, "https://github.com/myorg/cmaketool/archive/refs/tags/${tag}.tar.gz", server.URL+"/cmaketool-${tag}.tar.gz")

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=cmaketool\nPV=3.0.0\nset -euo pipefail\n"+resolvedScript)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	for k, v := range stepEnv {
		if s, ok := v.(string); ok {
			cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
		}
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "CMake process failed: %s", string(out))

	// Verify ebuild
	pkgDir := filepath.Join(overlayDir, "app-admin", "cmaketool")
	ebuildPath := filepath.Join(pkgDir, "cmaketool-3.0.0.ebuild")
	ebuildBytes, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)
	ebuildContent := string(ebuildBytes)

	require.Contains(t, ebuildContent, `KEYWORDS="~amd64"`)
	require.Contains(t, ebuildContent, `LICENSE+="Apache-2.0"`)
	require.Contains(t, ebuildContent, `DEPEND=`)

	// Real g2 cache generate
	cacheCmd := exec.Command("g2", "cache", "generate", "-repo", overlayDir, "app-admin/cmaketool")
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "real g2 cache generate failed: %s", string(cacheOut))

	verifyGeneratedG2Metadata(t, overlayDir, ebuildPath)

	// Real g2 lint
	lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", overlayDir, "app-admin/cmaketool")
	lintOut, err := lintCmd.CombinedOutput()
	lintStr := string(lintOut)
	require.NoError(t, err, "real g2 lint must pass: %s", lintStr)
	require.NotContains(t, lintStr, "[Error]")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v3.1.0'\n"), 0755))
	verifyFailedReleaseRestores(t, pkgDir, githubOutput, cmd, cmd.Args[2])
}

// Re-run the generated process with a new matching tag whose required asset is missing.
func verifyFailedReleaseRestores(t *testing.T, pkgDir, githubOutput string, original *exec.Cmd, script string) {
	t.Helper()
	before := snapshotGeneratedPackage(t, pkgDir)
	require.NoError(t, os.WriteFile(githubOutput, nil, 0644))
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir, cmd.Env = original.Dir, original.Env
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "missing required release asset must fail: %s", out)
	require.Contains(t, string(out), "FAILED_RELEASE_ASSET:")
	output, err := os.ReadFile(githubOutput)
	require.NoError(t, err)
	require.Empty(t, output)
	require.Equal(t, before, snapshotGeneratedPackage(t, pkgDir))
}

// Compare the real parser/cache output with shell-evaluated metadata, then check
// every DIST name, including architecture conditions and rename expressions.
func verifyGeneratedG2Metadata(t *testing.T, overlayDir, ebuildPath string) {
	t.Helper()
	out, err := exec.Command("bash", "-n", ebuildPath).CombinedOutput()
	require.NoError(t, err, "generated ebuild shell syntax: %s", out)
	ebuild, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)
	lines := strings.Split(string(ebuild), "\n")
	var keywordsAssignments int
	for _, line := range lines {
		if strings.HasPrefix(line, "KEYWORDS=") {
			keywordsAssignments++
		}
		require.False(t, strings.HasPrefix(line, "KEYWORDS+="), "KEYWORDS must not be appended to")
		if strings.HasPrefix(line, "SRC_URI=") || strings.HasPrefix(line, "SRC_URI+=") || strings.HasPrefix(line, "KEYWORDS=") {
			assertIssue172Widths(t, []string{line})
		}
	}
	require.Equal(t, 1, keywordsAssignments, "KEYWORDS must be defined exactly once")
	packageName := filepath.Base(filepath.Dir(ebuildPath))
	category := filepath.Base(filepath.Dir(filepath.Dir(ebuildPath)))
	p := strings.TrimSuffix(filepath.Base(ebuildPath), ".ebuild")
	pv := strings.TrimPrefix(p, packageName+"-")
	expected := evalIssue172Field(t, lines, "SRC_URI", fmt.Sprintf("P=%s\nPN=%s\nPV=%s", p, packageName, pv))
	cache, err := os.ReadFile(filepath.Join(overlayDir, "metadata", "md5-cache", category, p))
	require.NoError(t, err)
	var records []string
	for _, line := range strings.Split(string(cache), "\n") {
		if strings.HasPrefix(line, "SRC_URI=") {
			records = append(records, strings.TrimPrefix(line, "SRC_URI="))
		}
	}
	require.Len(t, records, 1, "exactly one physical SRC_URI cache record")
	require.NotContains(t, records[0], "\t")
	require.NotContains(t, records[0], "\r")
	require.Equal(t, strings.Fields(expected), strings.Fields(records[0]))
	tokens := strings.Fields(records[0])
	var expectedDist []string
	for i, token := range tokens {
		if !strings.HasPrefix(token, "http://") && !strings.HasPrefix(token, "https://") {
			continue
		}
		u, err := url.Parse(token)
		require.NoError(t, err)
		name := filepath.Base(u.Path)
		if i+2 < len(tokens) && tokens[i+1] == "->" {
			name = tokens[i+2]
		}
		if !slices.Contains(expectedDist, name) {
			expectedDist = append(expectedDist, name)
		}
	}
	require.NotEmpty(t, expectedDist)
	manifest, err := os.ReadFile(filepath.Join(filepath.Dir(ebuildPath), "Manifest"))
	require.NoError(t, err)
	var actualDist []string
	for _, line := range strings.Split(string(manifest), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[0] == "DIST" {
			actualDist = append(actualDist, fields[1])
		}
	}
	require.ElementsMatch(t, expectedDist, actualDist)
}

// TestIssue194_ReproduceAndVerifySharedUpdaterLintGating reproduces the operational
// failure reported in issue #194 / arrans_overlay PR #991 (run 42464010784)
// and asserts that the updated template ordering and severity threshold unblock publication.
func TestIssue194_ReproduceAndVerifySharedUpdaterLintGating(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	// Ensure md5-cache directory exists so g2 lint evaluates cache presence
	require.NoError(t, os.MkdirAll(filepath.Join(overlayDir, "metadata", "md5-cache", "app-text"), 0755))

	tarAmd64 := createTarGzFixture(t, []string{"header", "README.md", "LICENSE"})
	tarArm64 := createTarGzFixture(t, []string{"header", "README.md", "LICENSE"})
	tar386 := createTarGzFixture(t, []string{"header", "README.md", "LICENSE"})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		path := r.URL.Path
		switch {
		case strings.Contains(path, "386"):
			_, _ = w.Write(tar386)
		case strings.Contains(path, "arm64"):
			_, _ = w.Write(tarArm64)
		default:
			_, _ = w.Write(tarAmd64)
		}
	}))
	defer server.Close()

	// Downstream app-text/header-bin configuration from current.config
	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/arran4/header
Category app-text
EbuildName header-bin.ebuild
Description Go CLI and library for extracting, validating, editing and visualizing website metadata
Homepage https://github.com/arran4/header
License MIT
ProgramName header
Document amd64=>header_${VERSION}_linux_amd64.tar.gz > LICENSE > LICENSE
Document amd64=>header_${VERSION}_linux_amd64.tar.gz > README.md > README.md
Document arm64=>header_${VERSION}_linux_arm64.tar.gz > LICENSE > LICENSE
Document arm64=>header_${VERSION}_linux_arm64.tar.gz > README.md > README.md
Document x86=>header_${VERSION}_linux_386.tar.gz > LICENSE > LICENSE
Document x86=>header_${VERSION}_linux_386.tar.gz > README.md > README.md
Binary amd64=>header_${VERSION}_linux_amd64.tar.gz > header > header
Binary arm64=>header_${VERSION}_linux_arm64.tar.gz > header > header
Binary x86=>header_${VERSION}_linux_386.tar.gz > header > header
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-text-header-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	stepMap := make(map[string]map[string]any)
	for _, s := range steps {
		step := s.(map[string]any)
		if name, ok := step["name"].(string); ok {
			stepMap[name] = step
		}
	}

	// Verify step existence and attributes
	require.Contains(t, stepMap, "Generate md5-cache")
	require.Contains(t, stepMap, "Lint output")
	require.Contains(t, stepMap, "Commit and push changes")

	lintStep := stepMap["Lint output"]
	withMap := lintStep["with"].(map[string]any)
	actionStr := withMap["action"].(string)
	require.Equal(t, "lint -fail-severity error . ${{ env.ecn }}/${{ env.epn }}", actionStr)
	require.NotContains(t, actionStr, "PG0802")

	// Mock gh to return tag v0.0.5
	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v0.0.5'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	processStep := stepMap["Process each release"]
	processScript := processStep["run"].(string)
	resolvedProcess := resolveWorkflowEnv(processScript, workflow)
	resolvedProcess = strings.ReplaceAll(resolvedProcess, "https://github.com/arran4/header/releases/download/${tag}/", server.URL+"/arran4/header/releases/download/${tag}/")

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=header-bin\nPV=0.0.5\nset -euo pipefail\n"+resolvedProcess)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "Process each release failed: %s", string(out))

	pkgDir := filepath.Join(overlayDir, "app-text", "header-bin")
	ebuildPath := filepath.Join(pkgDir, "header-bin-0.0.5.ebuild")
	ebuildBytes, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)
	ebuildContent := string(ebuildBytes)

	// Verify intact, indivisible URLs exceeding 80 characters
	require.Contains(t, ebuildContent, `KEYWORDS="~amd64 ~arm64 ~x86"`)
	var hasLongLine bool
	for _, l := range strings.Split(ebuildContent, "\n") {
		if len(l) > 80 {
			hasLongLine = true
			break
		}
	}
	require.True(t, hasLongLine, "generated ebuild must have line >80 cols to test indivisible URLs")

	// Phase 1: Demonstrate old failure (without cache generate and default fail-severity warning)
	oldLintCmd := exec.Command("g2", "lint", "-disable-rule", "PG0802", overlayDir, "app-text/header-bin")
	oldLintOut, oldLintErr := oldLintCmd.CombinedOutput()
	require.Error(t, oldLintErr, "old lint configuration must fail on warnings: %s", string(oldLintOut))
	require.Contains(t, string(oldLintOut), "exceeding 80 positions")
	require.Contains(t, string(oldLintOut), "Missing md5-cache for ebuild header-bin-0.0.5")

	// Phase 2: Execute new Generate md5-cache step script
	cacheStep := stepMap["Generate md5-cache"]
	cacheScript := resolveWorkflowEnv(cacheStep["run"].(string), workflow)
	cacheCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+cacheScript)
	cacheCmd.Dir = overlayDir
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "Generate md5-cache step failed: %s", string(cacheOut))

	md5CachePath := filepath.Join(overlayDir, "metadata", "md5-cache", "app-text", "header-bin-0.0.5")
	_, err = os.Stat(md5CachePath)
	require.NoError(t, err, "md5-cache file must exist prior to lint")

	// Phase 3: Execute Lint output with -fail-severity error
	resolvedAction := resolveWorkflowEnv(actionStr, workflow)
	lintFields := strings.Fields(resolvedAction)
	require.Equal(t, "lint", lintFields[0])
	newLintCmd := exec.Command("g2", lintFields...)
	newLintCmd.Dir = overlayDir
	newLintOut, err := newLintCmd.CombinedOutput()
	newLintStr := string(newLintOut)
	require.NoError(t, err, "Lint output with -fail-severity error must succeed: %s", newLintStr)

	// Missing md5-cache must be completely eliminated
	require.NotContains(t, newLintStr, "Missing md5-cache")

	// Non-fatal warnings (e.g. line length > 80) must remain visible in output for diagnosis
	require.Contains(t, newLintStr, "exceeding 80 positions")
	require.NotContains(t, newLintStr, "[Error]")
}

// TestIssue194_NegativeGate_BlocksInvalidPublication tests that genuine errors
// in ebuilds, Manifests, or metadata still fail g2 lint under -fail-severity error,
// preventing publication of corrupted or invalid packages.
func TestIssue194_NegativeGate_BlocksInvalidPublication(t *testing.T) {
	verifyG2Available(t)

	tests := []struct {
		name        string
		setup       func(t *testing.T, pkgDir string)
		expectError string
	}{
		{
			name: "Missing Manifest file",
			setup: func(t *testing.T, pkgDir string) {
				writeValidMetadataXml(t, pkgDir)
				writeValidEbuild(t, pkgDir)
			},
			expectError: "[Error] Missing or unparsable Manifest file",
		},
		{
			name: "Distfile missing from Manifest",
			setup: func(t *testing.T, pkgDir string) {
				writeValidMetadataXml(t, pkgDir)
				require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"),
					[]byte("DIST other.tar.gz 100 BLAKE2B 123 SHA512 456\n"), 0644))
				require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "testpkg-1.0.0.ebuild"), []byte(`EAPI=8
DESCRIPTION="Valid description with enough characters"
HOMEPAGE="https://example.com"
SRC_URI="https://example.com/missing.tar.gz"
LICENSE="MIT"
SLOT="0"
KEYWORDS="~amd64"
`), 0644))
			},
			expectError: "distfile missing from Manifest: [ missing.tar.gz ]",
		},
		{
			name: "Invalid or missing metadata.xml",
			setup: func(t *testing.T, pkgDir string) {
				require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte(""), 0644))
				writeValidEbuild(t, pkgDir)
			},
			expectError: "[Error] Invalid or missing metadata.xml",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			overlayDir, cleanup := setupHermeticG2Overlay(t)
			defer cleanup()

			pkgDir := filepath.Join(overlayDir, "app-text", "testpkg")
			require.NoError(t, os.MkdirAll(pkgDir, 0755))
			tc.setup(t, pkgDir)

			// Generate cache
			_ = exec.Command("g2", "cache", "generate", "-repo", overlayDir, "app-text/testpkg").Run()

			// Run lint with the updater policy: -fail-severity error (without obsolete -disable-rule PG0802)
			lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", overlayDir, "app-text/testpkg")
			out, err := lintCmd.CombinedOutput()
			require.Error(t, err, "lint must fail for %s: %s", tc.name, string(out))
			require.Contains(t, string(out), tc.expectError)
		})
	}
}

func writeValidMetadataXml(t *testing.T, pkgDir string) {
	t.Helper()
	xmlContent := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE pkgmetadata SYSTEM "https://www.gentoo.org/dtd/metadata.dtd">
<pkgmetadata>
	<maintainer type="person">
		<email>test@example.com</email>
	</maintainer>
</pkgmetadata>
`
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "metadata.xml"), []byte(xmlContent), 0644))
}

func writeValidEbuild(t *testing.T, pkgDir string) {
	t.Helper()
	ebuildContent := `# Copyright 2026 Gentoo Authors
# Distributed under the terms of the GNU General Public License v2
EAPI=8
DESCRIPTION="Valid test package description with length"
HOMEPAGE="https://example.com"
LICENSE="MIT"
SLOT="0"
KEYWORDS="~amd64"
`
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "testpkg-1.0.0.ebuild"), []byte(ebuildContent), 0644))
}

// TestIssue194_AppImage_UpdaterLintGating verifies that Github AppImage release
// updater workflows correctly generate md5-cache before linting and pass real g2 lint.
func TestIssue194_AppImage_UpdaterLintGating(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	require.NoError(t, os.MkdirAll(filepath.Join(overlayDir, "metadata", "md5-cache", "app-misc"), 0755))

	appImageData := []byte("#!/bin/sh\necho 'AppImage mock'\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(appImageData)
	}))
	defer server.Close()

	configString := `Type Github AppImage Release
GithubProjectUrl https://github.com/myorg/myapp
EbuildName myapp-appimage
Category app-misc
Description Desktop AppImage Application
Homepage https://myorg.github.io/myapp
License AGPL-3
Binary amd64=>myapp-${TAG}-x86_64.AppImage > myapp.AppImage
DesktopFile myapp.desktop
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-misc-myapp-appimage-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	stepMap := make(map[string]map[string]any)
	for _, s := range steps {
		step := s.(map[string]any)
		if name, ok := step["name"].(string); ok {
			stepMap[name] = step
		}
	}

	require.Contains(t, stepMap, "Generate md5-cache")
	require.Contains(t, stepMap, "Lint output")
	require.Contains(t, stepMap, "Commit and push changes")

	actionStr := stepMap["Lint output"]["with"].(map[string]any)["action"].(string)
	require.Equal(t, "lint -fail-severity error . ${{ env.ecn }}/${{ env.epn }}", actionStr)
	require.NotContains(t, actionStr, "PG0802")

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v1.0.0'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	processStep := stepMap["Process each release"]
	processScript := processStep["run"].(string)
	resolvedProcess := resolveWorkflowEnv(processScript, workflow)
	resolvedProcess = strings.ReplaceAll(resolvedProcess, "https://github.com/myorg/myapp/releases/download/${tag}/", server.URL+"/")

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=myapp-appimage\nPV=1.0.0\nset -euo pipefail\n"+resolvedProcess)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "Process each release failed: %s", string(out))

	// Execute Generate md5-cache
	cacheStep := stepMap["Generate md5-cache"]
	cacheScript := resolveWorkflowEnv(cacheStep["run"].(string), workflow)
	cacheCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+cacheScript)
	cacheCmd.Dir = overlayDir
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "Generate md5-cache step failed: %s", string(cacheOut))

	md5CachePath := filepath.Join(overlayDir, "metadata", "md5-cache", "app-misc", "myapp-appimage-1.0.0")
	_, err = os.Stat(md5CachePath)
	require.NoError(t, err, "md5-cache file must exist prior to lint")

	// Execute Lint output with real g2
	resolvedAction := resolveWorkflowEnv(actionStr, workflow)
	lintFields := strings.Fields(resolvedAction)
	newLintCmd := exec.Command("g2", lintFields...)
	newLintCmd.Dir = overlayDir
	newLintOut, err := newLintCmd.CombinedOutput()
	require.NoError(t, err, "AppImage lint output must pass: %s", string(newLintOut))
}

func setupMultiMasterG2Overlay(t *testing.T, masters string) (string, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "g2_multi_master_*")
	require.NoError(t, err)

	cleanup := func() {
		_ = os.RemoveAll(tempDir)
	}

	profilesDir := filepath.Join(tempDir, "profiles")
	require.NoError(t, os.MkdirAll(profilesDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "repo_name"), []byte("test-overlay\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "eapi"), []byte("8\n"), 0644))

	categories := []string{"app-admin", "app-misc", "app-text", "net-im", "www-misc"}
	require.NoError(t, os.WriteFile(filepath.Join(profilesDir, "categories"), []byte(strings.Join(categories, "\n")+"\n"), 0644))

	for _, cat := range categories {
		require.NoError(t, os.MkdirAll(filepath.Join(tempDir, cat), 0755))
	}

	metadataDir := filepath.Join(tempDir, "metadata")
	require.NoError(t, os.MkdirAll(metadataDir, 0755))
	layoutConf := fmt.Sprintf("masters = %s\ncache-formats = md5-dict\nthin-manifests = true\n", masters)
	require.NoError(t, os.WriteFile(filepath.Join(metadataDir, "layout.conf"), []byte(layoutConf), 0644))

	licensesDir := filepath.Join(tempDir, "licenses")
	require.NoError(t, os.MkdirAll(licensesDir, 0755))
	for _, lic := range []string{"MIT", "AGPL-3", "Apache-2.0", "GPL-3", "BSD"} {
		require.NoError(t, os.WriteFile(filepath.Join(licensesDir, lic), []byte(lic+" License\n"), 0644))
	}

	return tempDir, cleanup
}

// TestIssue197_FlutterAppImage_MissingMastersCI reproduces the exact Issue #197 failure scenario:
// a multi-master overlay declaring "masters = gentoo guru hyproverlay", generating an AppImage
// (flutter-google-datastore-appimage) that inherits Gentoo's xdg-utils eclass, executed on a runner
// where masters are unavailable. Verifies that md5-cache generation reports an explicit CI skip notice,
// does not fail the job, does not fabricate false green cache, and successfully passes the lint gate.
func TestIssue197_FlutterAppImage_MissingMastersCI(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupMultiMasterG2Overlay(t, "gentoo guru hyproverlay")
	defer cleanup()

	appImageData := []byte("#!/bin/sh\necho 'flutter-google-datastore mock'\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(appImageData)
	}))
	defer server.Close()

	configString := `Type Github AppImage Release
GithubProjectUrl https://github.com/arran4/flutter-google-datastore
EbuildName flutter-google-datastore-appimage
Category app-misc
Description Flutter Google Datastore AppImage
Homepage https://github.com/arran4/flutter-google-datastore
License MIT
Binary amd64=>flutter-google-datastore-${TAG}-x86_64.AppImage > flutter-google-datastore.AppImage
DesktopFile flutter-google-datastore.desktop
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-misc-flutter-google-datastore-appimage-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	stepMap := make(map[string]map[string]any)
	for _, s := range steps {
		step := s.(map[string]any)
		if name, ok := step["name"].(string); ok {
			stepMap[name] = step
		}
	}

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v0.1.35'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	processStep := stepMap["Process each release"]
	processScript := processStep["run"].(string)
	resolvedProcess := resolveWorkflowEnv(processScript, workflow)
	resolvedProcess = strings.ReplaceAll(resolvedProcess, "https://github.com/arran4/flutter-google-datastore/releases/download/${tag}/", server.URL+"/")

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=flutter-google-datastore-appimage\nPV=0.1.35\nset -euo pipefail\n"+resolvedProcess)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	procOut, err := cmd.CombinedOutput()
	require.NoError(t, err, "Process each release failed: %s", string(procOut))

	// Verify generated ebuild inherits xdg-utils
	ebuildPath := filepath.Join(overlayDir, "app-misc", "flutter-google-datastore-appimage", "flutter-google-datastore-appimage-0.1.35.ebuild")
	ebuildBytes, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)
	require.Contains(t, string(ebuildBytes), "inherit xdg-utils")

	// Execute Generate md5-cache step: must succeed by logging explicit skip notice, not crashing
	cacheStep := stepMap["Generate md5-cache"]
	cacheScript := resolveWorkflowEnv(cacheStep["run"].(string), workflow)
	cacheCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+cacheScript)
	cacheCmd.Dir = overlayDir
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "Generate md5-cache step must not fail in CI mode: %s", string(cacheOut))
	require.Contains(t, string(cacheOut), "Cache preserved:")
	require.Contains(t, string(cacheOut), "unavailable masters permitted by CI policy")
	require.NotContains(t, string(cacheOut), "Cache generation completed successfully.")

	// Crucial invariant: no false green cache file was published
	md5CachePath := filepath.Join(overlayDir, "metadata", "md5-cache", "app-misc", "flutter-google-datastore-appimage-0.1.35")
	_, statErr := os.Stat(md5CachePath)
	require.True(t, os.IsNotExist(statErr), "md5-cache must NOT be fabricated when masters are unavailable")

	// Execute Lint output step: real g2 lint must pass with non-fatal cache warning
	actionStr := stepMap["Lint output"]["with"].(map[string]any)["action"].(string)
	resolvedAction := resolveWorkflowEnv(actionStr, workflow)
	lintFields := strings.Fields(resolvedAction)
	lintCmd := exec.Command("g2", lintFields...)
	lintCmd.Dir = overlayDir
	lintOut, err := lintCmd.CombinedOutput()
	require.NoError(t, err, "real g2 lint must pass: %s", string(lintOut))
	require.NotContains(t, string(lintOut), "[Error]")
}

// TestIssue197_LemmyNotifyAppImage_MissingMastersCI verifies net-im/lemmy-notify-appimage
// in the same missing-master CI context.
func TestIssue197_LemmyNotifyAppImage_MissingMastersCI(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupMultiMasterG2Overlay(t, "gentoo guru hyproverlay")
	defer cleanup()

	appImageData := []byte("#!/bin/sh\necho 'lemmy-notify mock'\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(appImageData)
	}))
	defer server.Close()

	configString := `Type Github AppImage Release
GithubProjectUrl https://github.com/arran4/lemmy-notify
EbuildName lemmy-notify-appimage
Category net-im
Description Lemmy Notify AppImage
Homepage https://github.com/arran4/lemmy-notify
License MIT
Binary amd64=>lemmy-notify-${TAG}-x86_64.AppImage > lemmy-notify.AppImage
DesktopFile lemmy-notify.desktop
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "net-im-lemmy-notify-appimage-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	stepMap := make(map[string]map[string]any)
	for _, s := range steps {
		step := s.(map[string]any)
		if name, ok := step["name"].(string); ok {
			stepMap[name] = step
		}
	}

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v0.0.4'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	processStep := stepMap["Process each release"]
	processScript := processStep["run"].(string)
	resolvedProcess := resolveWorkflowEnv(processScript, workflow)
	resolvedProcess = strings.ReplaceAll(resolvedProcess, "https://github.com/arran4/lemmy-notify/releases/download/${tag}/", server.URL+"/")

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=lemmy-notify-appimage\nPV=0.0.4\nset -euo pipefail\n"+resolvedProcess)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	procOut, err := cmd.CombinedOutput()
	require.NoError(t, err, "Process each release failed: %s", string(procOut))

	// Verify generated ebuild inherits xdg-utils
	ebuildPath := filepath.Join(overlayDir, "net-im", "lemmy-notify-appimage", "lemmy-notify-appimage-0.0.4.ebuild")
	ebuildBytes, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)
	require.Contains(t, string(ebuildBytes), "inherit xdg-utils")

	// Execute Generate md5-cache step: must succeed with explicit skip notice
	cacheStep := stepMap["Generate md5-cache"]
	cacheScript := resolveWorkflowEnv(cacheStep["run"].(string), workflow)
	cacheCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+cacheScript)
	cacheCmd.Dir = overlayDir
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "Generate md5-cache step must not fail in CI mode: %s", string(cacheOut))
	require.Contains(t, string(cacheOut), "Cache preserved:")
	require.Contains(t, string(cacheOut), "unavailable masters permitted by CI policy")
	require.NotContains(t, string(cacheOut), "Cache generation completed successfully.")

	// Verify no false green cache file was created
	md5CachePath := filepath.Join(overlayDir, "metadata", "md5-cache", "net-im", "lemmy-notify-appimage-0.0.4")
	_, statErr := os.Stat(md5CachePath)
	require.True(t, os.IsNotExist(statErr), "md5-cache must NOT be fabricated when masters are unavailable")

	// Execute Lint output step: real g2 lint must pass
	actionStr := stepMap["Lint output"]["with"].(map[string]any)["action"].(string)
	resolvedAction := resolveWorkflowEnv(actionStr, workflow)
	lintFields := strings.Fields(resolvedAction)
	lintCmd := exec.Command("g2", lintFields...)
	lintCmd.Dir = overlayDir
	lintOut, err := lintCmd.CombinedOutput()
	require.NoError(t, err, "real g2 lint must pass: %s", string(lintOut))
	require.NotContains(t, string(lintOut), "[Error]")
}

// TestIssue197_AppImage_NegativeLintGate verifies that genuine errors (such as distfile mismatch)
// still fail the lint gate and prevent publication even when cache generation is skipped.
func TestIssue197_AppImage_NegativeLintGate(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupMultiMasterG2Overlay(t, "gentoo guru hyproverlay")
	defer cleanup()

	pkgDir := filepath.Join(overlayDir, "app-misc", "flutter-google-datastore-appimage")
	require.NoError(t, os.MkdirAll(pkgDir, 0755))

	// Invalid Manifest: declares a distfile that does not match ebuild SRC_URI
	manifestContent := "DIST wrong-file.tar.gz 1234 BLAKE2B abc SHA512 def\n"
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte(manifestContent), 0644))

	ebuildContent := `# Copyright 2026 Arrans Overlay Authors
# Distributed under the terms of the GNU General Public License v2

EAPI=8

inherit xdg-utils

DESCRIPTION="Flutter Google Datastore AppImage"
HOMEPAGE="https://github.com/arran4/flutter-google-datastore"
SRC_URI="https://example.test/flutter-google-datastore-0.1.35.tar.gz"
LICENSE="MIT"
SLOT="0"
KEYWORDS="~amd64"
`
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "flutter-google-datastore-appimage-0.1.35.ebuild"), []byte(ebuildContent), 0644))

	metadataContent := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE pkgmetadata SYSTEM "https://www.gentoo.org/dtd/metadata.dtd">
<pkgmetadata>
	<maintainer type="person">
		<email>maintainer@example.com</email>
	</maintainer>
</pkgmetadata>
`
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "metadata.xml"), []byte(metadataContent), 0644))

	lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", overlayDir, "app-misc/flutter-google-datastore-appimage")
	lintOut, err := lintCmd.CombinedOutput()
	require.Error(t, err, "lint must fail on genuine error (missing distfile)")
	require.Contains(t, string(lintOut), "[Error]")
}

// TestIssue197_AppImage_WithMastersProvided verifies behavior when master repositories ARE provided:
// - A simple eclass without control flow allows authoritative cache generation.
// - An eclass requiring Portage evaluation reports a clear notice when Portage is unavailable.
func TestIssue197_AppImage_WithMastersProvided(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupMultiMasterG2Overlay(t, "gentoo guru hyproverlay")
	defer cleanup()

	// Create master repository trees
	gentooDir := filepath.Join(overlayDir, "masters", "gentoo")
	guruDir := filepath.Join(overlayDir, "masters", "guru")
	hyprDir := filepath.Join(overlayDir, "masters", "hyproverlay")
	for _, m := range []struct {
		dir  string
		name string
	}{
		{gentooDir, "gentoo"},
		{guruDir, "guru"},
		{hyprDir, "hyproverlay"},
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(m.dir, "profiles"), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(m.dir, "profiles", "repo_name"), []byte(m.name+"\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(m.dir, "profiles", "eapi"), []byte("8\n"), 0644))
	}

	// In gentoo, add real xdg-utils with PMS control flow, and a simple static eclass
	gentooEclassDir := filepath.Join(gentooDir, "eclass")
	require.NoError(t, os.MkdirAll(gentooEclassDir, 0755))
	realXdgUtils := `# Copyright 1999-2024 Gentoo Authors
# Distributed under the terms of the GNU General Public License v2
case ${EAPI} in
	7|8) ;;
	*) die "${ECLASS}: EAPI ${EAPI:-0} not supported" ;;
esac
xdg_desktop_database_update() { :; }
`
	require.NoError(t, os.WriteFile(filepath.Join(gentooEclassDir, "xdg-utils.eclass"), []byte(realXdgUtils), 0644))
	simpleEclass := `# Static simple eclass
SIMPLE_VAR="1"
`
	require.NoError(t, os.WriteFile(filepath.Join(gentooEclassDir, "test-simple.eclass"), []byte(simpleEclass), 0644))

	g2MastersEnv := fmt.Sprintf("gentoo=%s,guru=%s,hyproverlay=%s", gentooDir, guruDir, hyprDir)

	t.Run("StaticEclassProducesAuthoritativeCache", func(t *testing.T) {
		pkgDir := filepath.Join(overlayDir, "app-misc", "simple-app")
		require.NoError(t, os.MkdirAll(pkgDir, 0755))
		ebuildContent := `# Copyright 2026 Arrans Overlay Authors
# Distributed under the terms of the GNU General Public License v2
EAPI=8
inherit test-simple
DESCRIPTION="Simple App"
HOMEPAGE="https://example.test/simple"
SRC_URI="https://example.test/simple-1.0.tar.gz"
LICENSE="MIT"
SLOT="0"
KEYWORDS="~amd64"
`
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "simple-app-1.0.ebuild"), []byte(ebuildContent), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte("DIST simple-1.0.tar.gz 100 SHA512 a BLAKE2B b\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "metadata.xml"), []byte(`<?xml version="1.0" encoding="UTF-8"?><pkgmetadata><maintainer type="person"><email>m@e.c</email></maintainer></pkgmetadata>`), 0644))

		// Discover the configured master repositories using the same flags as generated workflows.
		t.Setenv("G2_MASTER_REPOS", g2MastersEnv)
		cacheCmd := exec.Command("g2", "cache", "generate", "--discover-masters", "--skip-on-unavailable-metadata", "-repo", overlayDir, "app-misc/simple-app")
		out, err := cacheCmd.CombinedOutput()
		require.NoError(t, err, "cache generate must succeed for static eclass: %s", string(out))

		// Cache file exists and passes verification
		cacheFile := filepath.Join(overlayDir, "metadata", "md5-cache", "app-misc", "simple-app-1.0")
		_, err = os.Stat(cacheFile)
		require.NoError(t, err, "md5-cache file must exist on disk")

		lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", overlayDir, "app-misc/simple-app")
		lintOut, err := lintCmd.CombinedOutput()
		require.NoError(t, err, "lint must pass: %s", string(lintOut))
	})

	t.Run("ControlFlowEclassRequiresPortageEvaluation", func(t *testing.T) {
		pkgDir := filepath.Join(overlayDir, "app-misc", "real-xdg-app")
		require.NoError(t, os.MkdirAll(pkgDir, 0755))
		ebuildContent := `# Copyright 2026 Arrans Overlay Authors
# Distributed under the terms of the GNU General Public License v2
EAPI=8
inherit xdg-utils
DESCRIPTION="Real XDG App"
HOMEPAGE="https://example.test/real-xdg"
SRC_URI="https://example.test/real-xdg-1.0.tar.gz"
LICENSE="MIT"
SLOT="0"
KEYWORDS="~amd64"
`
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "real-xdg-app-1.0.ebuild"), []byte(ebuildContent), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte("DIST real-xdg-1.0.tar.gz 100 SHA512 a BLAKE2B b\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "metadata.xml"), []byte(`<?xml version="1.0" encoding="UTF-8"?><pkgmetadata><maintainer type="person"><email>m@e.c</email></maintainer></pkgmetadata>`), 0644))

		// Run g2 cache generate directly to observe released g2 behavior on control flow
		cacheCmd := exec.Command("g2", "cache", "generate", "-repo", overlayDir, fmt.Sprintf("-master-repo=%s", g2MastersEnv), "app-misc/real-xdg-app")
		out, err := cacheCmd.CombinedOutput()
		require.Error(t, err, "g2 cache generate without Portage must fail closed on control flow eclasses")
		require.Contains(t, string(out), "Portage metadata evaluation unavailable in ci mode")

		// The CI opt-in preserves existing bytes and does not claim fresh metadata.
		cachePath := filepath.Join(overlayDir, "metadata", "md5-cache", "app-misc", "real-xdg-app-1.0")
		require.NoError(t, os.MkdirAll(filepath.Dir(cachePath), 0755))
		oldCache := []byte("DESCRIPTION=previous cache\n_md5_=previous\n")
		require.NoError(t, os.WriteFile(cachePath, oldCache, 0644))
		t.Setenv("G2_MASTER_REPOS", g2MastersEnv)
		skipCmd := exec.Command("g2", "cache", "generate", "--discover-masters", "--skip-on-unavailable-metadata", "-repo", overlayDir, "app-misc/real-xdg-app")
		skipOut, err := skipCmd.CombinedOutput()
		require.NoError(t, err, "%s", skipOut)
		require.Contains(t, string(skipOut), "Cache preserved:")
		require.NotContains(t, string(skipOut), "Cache generation completed successfully.")
		gotCache, err := os.ReadFile(cachePath)
		require.NoError(t, err)
		require.Equal(t, oldCache, gotCache)
		require.NoError(t, os.Remove(cachePath))

		// Verify that g2 cache verify in CI mode reports explicit skip
		verifyCmd := exec.Command("g2", "cache", "verify", "-mode=ci", "-repo", overlayDir, "app-misc/real-xdg-app")
		verOut, verErr := verifyCmd.CombinedOutput()
		require.NoError(t, verErr, "cache verify -mode=ci must pass with skipped check: %s", string(verOut))
		require.Contains(t, string(verOut), "Skipped md5-dict cache")

		// Verify lint passes
		lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", overlayDir, "app-misc/real-xdg-app")
		lintOut, err := lintCmd.CombinedOutput()
		require.NoError(t, err, "lint must pass: %s", string(lintOut))
	})
}

// TestIssue197_OrdinaryBinary_Unaffected ensures that ordinary binary workflows without inherited eclasses
// remain completely unaffected by multi-master overlay settings, successfully producing authoritative cache.
func TestIssue197_OrdinaryBinary_Unaffected(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupMultiMasterG2Overlay(t, "gentoo guru hyproverlay")
	defer cleanup()

	tarData := createTarGzFixture(t, []string{"mytool"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(tarData)
	}))
	defer server.Close()

	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/myorg/mytool
EbuildName mytool-bin
Category app-admin
Description Developer utility tool
Homepage https://myorg.github.io/mytool
License MIT
Binary amd64=>mytool-${TAG}-linux-amd64.tar.gz > mytool > mytool
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-admin-mytool-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	stepMap := make(map[string]map[string]any)
	for _, s := range steps {
		step := s.(map[string]any)
		if name, ok := step["name"].(string); ok {
			stepMap[name] = step
		}
	}

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v1.0.0'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	processStep := stepMap["Process each release"]
	processScript := processStep["run"].(string)
	resolvedProcess := resolveWorkflowEnv(processScript, workflow)
	resolvedProcess = strings.ReplaceAll(resolvedProcess, "https://github.com/myorg/mytool/releases/download/${tag}/", server.URL+"/")

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=mytool-bin\nPV=1.0.0\nset -euo pipefail\n"+resolvedProcess)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	procOut, err := cmd.CombinedOutput()
	require.NoError(t, err, "Process each release failed: %s", string(procOut))

	// Execute Generate md5-cache step: must generate authoritative cache for ordinary binary
	cacheStep := stepMap["Generate md5-cache"]
	cacheScript := resolveWorkflowEnv(cacheStep["run"].(string), workflow)
	cacheCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+cacheScript)
	cacheCmd.Dir = overlayDir
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "Generate md5-cache step must succeed: %s", string(cacheOut))

	md5CachePath := filepath.Join(overlayDir, "metadata", "md5-cache", "app-admin", "mytool-bin-1.0.0")
	_, statErr := os.Stat(md5CachePath)
	require.NoError(t, statErr, "authoritative md5-cache file MUST exist on disk for ordinary binary")

	// Verify lint passes
	actionStr := stepMap["Lint output"]["with"].(map[string]any)["action"].(string)
	resolvedAction := resolveWorkflowEnv(actionStr, workflow)
	lintFields := strings.Fields(resolvedAction)
	lintCmd := exec.Command("g2", lintFields...)
	lintCmd.Dir = overlayDir
	lintOut, err := lintCmd.CombinedOutput()
	require.NoError(t, err, "real g2 lint must pass: %s", string(lintOut))
	require.NotContains(t, string(lintOut), "[Error]")
}

// TestIssue1034_Scenario1_AppImageUpgrade_UnavailableMasters_ConsistentManifest reproduces the exact failure
// observed in arrans_overlay PR #991 / issue #1034:
// Upgrading an AppImage ebuild (inheriting xdg-utils) on a runner without Gentoo master context.
// G2 defers source-uncertain deduplication before mutating the package, keeping
// both ebuilds, their cache entries and referenced distfiles consistent.
func TestIssue1034_Scenario1_AppImageUpgrade_UnavailableMasters_ConsistentManifest(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupMultiMasterG2Overlay(t, "gentoo guru hyproverlay")
	defer cleanup()

	appImageData := []byte("#!/bin/sh\necho 'flutter-google-datastore mock'\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(appImageData)
	}))
	defer server.Close()

	// Pre-seed 0.1.35 ebuild and Manifest
	pkgDir := filepath.Join(overlayDir, "app-misc", "flutter-google-datastore-appimage")
	require.NoError(t, os.MkdirAll(pkgDir, 0755))
	ebuild0135 := `# Copyright 2026 Gentoo Authors
# Distributed under the terms of the GNU General Public License v2

EAPI=8

inherit xdg-utils

DESCRIPTION="Flutter Google Datastore AppImage"
HOMEPAGE="https://github.com/arran4/flutter-google-datastore"
SRC_URI="https://github.com/arran4/flutter-google-datastore/releases/download/v0.1.35/flutter_google_datastore-v0.1.35-linux.AppImage -> flutter-google-datastore-appimage-0.1.35-flutter_google_datastore-0.1.35-linux.AppImage"
LICENSE="AGPL-3"
SLOT="0"
KEYWORDS="~amd64"
`
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "flutter-google-datastore-appimage-0.1.35.ebuild"), []byte(ebuild0135), 0644))
	manifest0135 := `DIST flutter-google-datastore-appimage-0.1.35-flutter_google_datastore-0.1.35-linux.AppImage 47 BLAKE2B a3087d782d9437391d04700c0d97e0db28eb4767654a50d08e2c5920d00016a1504dfd76f34a40000645ffbeb0410170462432f1a04bc704800a88bd165ca852 SHA512 c643c3335df4549bed685f3f58e6970c513cacf6b9f8ba244bb64379f90022e2f1b102eeb9ea7a8b186c08a98c6561c411f9b644ef8abbd61e3c0eed116c5472
`
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte(manifest0135), 0644))

	metadataXML := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE pkgmetadata SYSTEM "https://www.gentoo.org/dtd/metadata.dtd">
<pkgmetadata>
	<maintainer type="person">
		<email>test@example.com</email>
		<name>Test</name>
	</maintainer>
</pkgmetadata>
`
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "metadata.xml"), []byte(metadataXML), 0644))

	// Pre-seed old-version md5-cache entry and an unrelated package cache entry
	md5CacheCatDir := filepath.Join(overlayDir, "metadata", "md5-cache", "app-misc")
	require.NoError(t, os.MkdirAll(md5CacheCatDir, 0755))
	oldCacheContent := "EAPI=8\nSLOT=0\nKEYWORDS=~amd64\n_md5_=oldcache0135\n"
	oldCachePath := filepath.Join(md5CacheCatDir, "flutter-google-datastore-appimage-0.1.35")
	require.NoError(t, os.WriteFile(oldCachePath, []byte(oldCacheContent), 0644))
	unrelatedCacheContent := "EAPI=8\n_md5_=unrelated10\n"
	unrelatedCachePath := filepath.Join(md5CacheCatDir, "unrelated-pkg-1.0")
	require.NoError(t, os.WriteFile(unrelatedCachePath, []byte(unrelatedCacheContent), 0644))

	configString := `Type Github AppImage Release
GithubProjectUrl https://github.com/arran4/flutter-google-datastore
EbuildName flutter-google-datastore-appimage
Category app-misc
Description Flutter Google Datastore AppImage
Homepage https://github.com/arran4/flutter-google-datastore
License AGPL-3
Binary amd64=>flutter_google_datastore-${TAG}-linux.AppImage > flutter-google-datastore.AppImage
DesktopFile flutter-google-datastore.desktop
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-misc-flutter-google-datastore-appimage-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	stepMap := make(map[string]map[string]any)
	for _, s := range steps {
		step := s.(map[string]any)
		if name, ok := step["name"].(string); ok {
			stepMap[name] = step
		}
	}

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v0.1.46'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	// Step 1: Process each release
	processStep := stepMap["Process each release"]
	processScript := processStep["run"].(string)
	resolvedProcess := resolveWorkflowEnv(processScript, workflow)
	resolvedProcess = strings.ReplaceAll(resolvedProcess, "https://github.com/arran4/flutter-google-datastore/releases/download/${tag}/", server.URL+"/")

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=flutter-google-datastore-appimage\nPV=0.1.46\nset -euo pipefail\n"+resolvedProcess)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	procOut, err := cmd.CombinedOutput()
	require.NoError(t, err, "Process each release failed: %s", string(procOut))

	// Verify 0.1.46 ebuild was generated with AGPL-3
	ebuild0146Path := filepath.Join(pkgDir, "flutter-google-datastore-appimage-0.1.46.ebuild")
	ebuild0146Bytes, err := os.ReadFile(ebuild0146Path)
	require.NoError(t, err)
	require.Contains(t, string(ebuild0146Bytes), `AGPL-3`)

	// Step 2: Deduplicate ebuilds
	dedupStep := stepMap["Deduplicate ebuilds"]
	dedupScript := resolveWorkflowEnv(dedupStep["run"].(string), workflow)
	dedupCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+dedupScript)
	dedupCmd.Dir = overlayDir
	dedupOut, err := dedupCmd.CombinedOutput()
	require.NoError(t, err, "Deduplicate ebuilds step must succeed: %s", string(dedupOut))
	require.Contains(t, string(dedupOut), "deferred (source-uncertain)")

	// Both ebuilds must be present
	_, stat0135 := os.Stat(filepath.Join(pkgDir, "flutter-google-datastore-appimage-0.1.35.ebuild"))
	require.NoError(t, stat0135, "0.1.35 ebuild must be retained when source authority is unavailable")
	_, stat0146 := os.Stat(ebuild0146Path)
	require.NoError(t, stat0146, "0.1.46 ebuild must be present")

	// Old-version md5-cache entry and unrelated package cache entry must both remain intact
	restoredCacheBytes, err := os.ReadFile(oldCachePath)
	require.NoError(t, err, "0.1.35 md5-cache entry must remain alongside 0.1.35 ebuild")
	require.Equal(t, oldCacheContent, string(restoredCacheBytes))
	unrelatedCacheBytes, err := os.ReadFile(unrelatedCachePath)
	require.NoError(t, err, "unrelated md5-cache entry must remain untouched")
	require.Equal(t, unrelatedCacheContent, string(unrelatedCacheBytes))

	// Manifest must contain both distfiles without orphaned entries
	manifestBytes, err := os.ReadFile(filepath.Join(pkgDir, "Manifest"))
	require.NoError(t, err)
	require.Contains(t, string(manifestBytes), "0.1.35")
	require.Contains(t, string(manifestBytes), "0.1.46")

	// Step 3: Generate md5-cache (must skip cleanly per CI policy)
	cacheStep := stepMap["Generate md5-cache"]
	cacheScript := resolveWorkflowEnv(cacheStep["run"].(string), workflow)
	cacheCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+cacheScript)
	cacheCmd.Dir = overlayDir
	cacheOut, err := cacheCmd.CombinedOutput()
	require.NoError(t, err, "Generate md5-cache must succeed in CI mode: %s", string(cacheOut))
	require.Contains(t, string(cacheOut), "Cache preserved:")
	require.Contains(t, string(cacheOut), "unavailable masters permitted by CI policy")
	require.NotContains(t, string(cacheOut), "Cache generation completed successfully.")

	// Step 4: Lint output
	actionStr := stepMap["Lint output"]["with"].(map[string]any)["action"].(string)
	resolvedAction := resolveWorkflowEnv(actionStr, workflow)
	lintFields := strings.Fields(resolvedAction)
	lintCmd := exec.Command("g2", lintFields...)
	lintCmd.Dir = overlayDir
	lintOut, err := lintCmd.CombinedOutput()
	require.NoError(t, err, "real g2 lint must pass: %s", string(lintOut))
	require.NotContains(t, string(lintOut), "[Error]")
	require.NotContains(t, string(lintOut), "Manifest entry for unused DIST file")
}

// TestIssue1034_Scenario2_AuthoritativeSourceResolution_CleansManifest verifies that ordinary binary releases
// without eclass dependencies authoritatively deduplicate ebuilds and clean obsolete Manifest entries.
func TestIssue1034_Scenario2_AuthoritativeSourceResolution_CleansManifest(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	tarData := createTarGzFixture(t, []string{"mytool", "README.md", "LICENSE"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(tarData)
	}))
	defer server.Close()

	// Pre-seed 1.0.0 ebuild and Manifest
	pkgDir := filepath.Join(overlayDir, "app-admin", "mytool-bin")
	require.NoError(t, os.MkdirAll(pkgDir, 0755))
	ebuild100 := `# Copyright 2026 Gentoo Authors
# Distributed under the terms of the GNU General Public License v2

EAPI=8

DESCRIPTION="Developer utility tool"
HOMEPAGE="https://myorg.github.io/mytool"
SRC_URI="https://github.com/myorg/mytool/releases/download/v1.0.0/mytool-v1.0.0-linux-amd64.tar.gz -> mytool-bin-1.0.0-mytool-1.0.0-linux-amd64.tar.gz"
LICENSE="MIT"
SLOT="0"
KEYWORDS="~amd64"
`
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "mytool-bin-1.0.0.ebuild"), []byte(ebuild100), 0644))
	// Upsert manifest entry for 1.0.0 using real g2
	manifestUpsertCmd := exec.Command("g2", "manifest", "upsert-from-url", server.URL+"/mytool-v1.0.0-linux-amd64.tar.gz", "mytool-bin-1.0.0-mytool-1.0.0-linux-amd64.tar.gz", filepath.Join(pkgDir, "Manifest"))
	manifestUpsertOut, err := manifestUpsertCmd.CombinedOutput()
	require.NoError(t, err, "upsert initial manifest: %s", string(manifestUpsertOut))

	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/myorg/mytool
EbuildName mytool-bin
Category app-admin
Description Developer utility tool
Homepage https://myorg.github.io/mytool
License MIT
Binary amd64=>mytool-${TAG}-linux-amd64.tar.gz > mytool > mytool
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	testDate := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	err = configs[0].GenerateGithubWorkflow("test.config", testDate, tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-admin-mytool-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	stepMap := make(map[string]map[string]any)
	for _, s := range steps {
		step := s.(map[string]any)
		if name, ok := step["name"].(string); ok {
			stepMap[name] = step
		}
	}

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v1.1.0'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	// Step 1: Process each release
	processStep := stepMap["Process each release"]
	processScript := processStep["run"].(string)
	resolvedProcess := resolveWorkflowEnv(processScript, workflow)
	resolvedProcess = strings.ReplaceAll(resolvedProcess, "https://github.com/myorg/mytool/releases/download/${tag}/", server.URL+"/")

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=mytool-bin\nPV=1.1.0\nset -euo pipefail\n"+resolvedProcess)
	cmd.Dir = overlayDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	procOut, err := cmd.CombinedOutput()
	require.NoError(t, err, "Process each release failed: %s", string(procOut))

	// Step 2: Deduplicate ebuilds
	dedupStep := stepMap["Deduplicate ebuilds"]
	dedupScript := resolveWorkflowEnv(dedupStep["run"].(string), workflow)
	dedupCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+dedupScript)
	dedupCmd.Dir = overlayDir
	dedupOut, err := dedupCmd.CombinedOutput()
	require.NoError(t, err, "Deduplicate ebuilds step must succeed: %s", string(dedupOut))
	require.NotContains(t, string(dedupOut), "deferred (source-uncertain)")

	// Obsolete 1.0.0 ebuild must be removed
	_, stat100 := os.Stat(filepath.Join(pkgDir, "mytool-bin-1.0.0.ebuild"))
	require.True(t, os.IsNotExist(stat100), "mytool-bin-1.0.0.ebuild must be removed by authoritative deduplication")

	// 1.1.0 ebuild must be present
	_, stat110 := os.Stat(filepath.Join(pkgDir, "mytool-bin-1.1.0.ebuild"))
	require.NoError(t, stat110, "mytool-bin-1.1.0.ebuild must be present")

	// Manifest must only contain 1.1.0 distfile
	manifestBytes, err := os.ReadFile(filepath.Join(pkgDir, "Manifest"))
	require.NoError(t, err)
	require.NotContains(t, string(manifestBytes), "1.0.0")
	require.Contains(t, string(manifestBytes), "1.1.0")

	// Step 3: Lint output must pass
	actionStr := stepMap["Lint output"]["with"].(map[string]any)["action"].(string)
	resolvedAction := resolveWorkflowEnv(actionStr, workflow)
	lintFields := strings.Fields(resolvedAction)
	lintCmd := exec.Command("g2", lintFields...)
	lintCmd.Dir = overlayDir
	lintOut, err := lintCmd.CombinedOutput()
	require.NoError(t, err, "real g2 lint must pass: %s", string(lintOut))
	require.NotContains(t, string(lintOut), "[Error]")
}

// TestIssue1034_Scenario3_RevisionHandling_GentooSemantics verifies that revision deduplication
// correctly expands ${P}, ${PV}, ${PVR}, and ${PF} across -r1 and -r2 ebuilds, removes only
// genuinely obsolete Manifest entries and md5-cache entries, and preserves shared distfiles.
func TestIssue1034_Scenario3_RevisionHandling_GentooSemantics(t *testing.T) {
	verifyG2Available(t)

	t.Run("AuthoritativeRevisionExpansion", func(t *testing.T) {
		overlayDir, cleanup := setupHermeticG2Overlay(t)
		defer cleanup()

		pkgDir := filepath.Join(overlayDir, "app-admin", "mytool-bin")
		require.NoError(t, os.MkdirAll(pkgDir, 0755))

		// Both -r1 and -r2 use ${P}, ${PV}, ${PVR}, and ${PF}.
		// ${P} and ${PV} resolve identically for both revisions (shared distfiles).
		// ${PVR} and ${PF} include -r1 vs -r2 (revision-specific distfiles).
		ebuildTemplate := `# Copyright 2026 Gentoo Authors
# Distributed under the terms of the GNU General Public License v2

EAPI=8

DESCRIPTION="Developer utility tool"
HOMEPAGE="https://myorg.github.io/mytool"
SRC_URI="https://example.com/${P}.tar.gz
	https://example.com/${PV}-shared.tar.gz
	https://example.com/${PVR}.patch
	https://example.com/${PF}.sig"
LICENSE="MIT"
SLOT="0"
KEYWORDS="~amd64"
`
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "mytool-bin-1.0.0-r1.ebuild"), []byte(ebuildTemplate), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "mytool-bin-1.0.0-r2.ebuild"), []byte(ebuildTemplate), 0644))

		// All fixture entries share ten controlled bytes; use actual digests so
		// structural Manifest validation cannot be mistaken for a revision bug.
		const blake2Digest = "52a092c005b621bd57e501a0aed950a76fefbb00d07aa43dadd6f53402cc25413749f0d3c62e8ca0a7dbae344841adea51d53f8b61d969a15d4a6318b576b8ac"
		const sha512Digest = "bb96c2fc40d2d54617d6f276febe571f623a8dadf0b734855299b0e107fda32cf6b69f2da32b36445d73690b93cbd0f7bfc20e0f7f28553d2a4428f23b716e90"
		var manifest strings.Builder
		for _, distfile := range []string{
			"mytool-bin-1.0.0.tar.gz", "1.0.0-shared.tar.gz",
			"1.0.0-r1.patch", "mytool-bin-1.0.0-r1.sig",
			"1.0.0-r2.patch", "mytool-bin-1.0.0-r2.sig",
		} {
			fmt.Fprintf(&manifest, "DIST %s 10 BLAKE2B %s SHA512 %s\n", distfile, blake2Digest, sha512Digest)
		}
		manifestContent := manifest.String()
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte(manifestContent), 0644))

		metadataXML := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE pkgmetadata SYSTEM "https://www.gentoo.org/dtd/metadata.dtd">
<pkgmetadata>
	<maintainer type="person">
		<email>test@example.com</email>
		<name>Test</name>
	</maintainer>
</pkgmetadata>
`
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "metadata.xml"), []byte(metadataXML), 0644))

		// Seed md5-cache entries for both -r1 and -r2
		md5CacheCatDir := filepath.Join(overlayDir, "metadata", "md5-cache", "app-admin")
		require.NoError(t, os.MkdirAll(md5CacheCatDir, 0755))
		require.NoError(t, os.WriteFile(filepath.Join(md5CacheCatDir, "mytool-bin-1.0.0-r1"), []byte("EAPI=8\n_md5_=r1\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(md5CacheCatDir, "mytool-bin-1.0.0-r2"), []byte("EAPI=8\n_md5_=r2\n"), 0644))

		configString := `Type Github Binary Release
GithubProjectUrl https://github.com/myorg/mytool
EbuildName mytool-bin
Category app-admin
Description Developer utility tool
Homepage https://myorg.github.io/mytool
License MIT
Binary amd64=>mytool-${TAG}-linux-amd64.tar.gz > mytool > mytool
`
		configs, err := ParseInputConfigReader(strings.NewReader(configString))
		require.NoError(t, err)
		tmpls, err := ParseWorkflowTemplates()
		require.NoError(t, err)
		err = configs[0].GenerateGithubWorkflow("test.config", time.Now(), tmpls, overlayDir, "1.0.0")
		require.NoError(t, err)

		yamlPath := filepath.Join(overlayDir, "app-admin-mytool-bin-update.yaml")
		yamlData, err := os.ReadFile(yamlPath)
		require.NoError(t, err)
		var workflow map[string]any
		require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

		steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
		var dedupScript string
		for _, s := range steps {
			step := s.(map[string]any)
			if step["name"] == "Deduplicate ebuilds" {
				dedupScript = resolveWorkflowEnv(step["run"].(string), workflow)
			}
		}
		require.NotEmpty(t, dedupScript)

		// A native deduplication can succeed yet the independent Manifest
		// verifier reject malformed hashes. Keep the pre-dedup package intact.
		malformed := strings.Replace(manifestContent, "BLAKE2B "+blake2Digest, "BLAKE2B 00", 1)
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte(malformed), 0644))
		invalidCmd := exec.Command("bash", "-c", "set -euo pipefail\n"+dedupScript)
		invalidCmd.Dir = overlayDir
		invalidOut, err := invalidCmd.CombinedOutput()
		require.Error(t, err, "invalid native Manifest must stop publication: %s", string(invalidOut))
		require.Contains(t, string(invalidOut), "digest length")
		for _, name := range []string{"mytool-bin-1.0.0-r1.ebuild", "mytool-bin-1.0.0-r2.ebuild"} {
			body, err := os.ReadFile(filepath.Join(pkgDir, name))
			require.NoError(t, err)
			require.Equal(t, ebuildTemplate, string(body))
		}
		cache, err := os.ReadFile(filepath.Join(md5CacheCatDir, "mytool-bin-1.0.0-r1"))
		require.NoError(t, err)
		require.Equal(t, "EAPI=8\n_md5_=r1\n", string(cache))
		rolledBack, err := os.ReadFile(filepath.Join(pkgDir, "Manifest"))
		require.NoError(t, err)
		require.Equal(t, malformed, string(rolledBack))
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte(manifestContent), 0644))

		dedupCmd := exec.Command("bash", "-c", "set -euo pipefail\n"+dedupScript)
		dedupCmd.Dir = overlayDir
		dedupOut, err := dedupCmd.CombinedOutput()
		require.NoError(t, err, "Deduplicate ebuilds step must succeed: %s", string(dedupOut))
		require.NotContains(t, string(dedupOut), "deferred (source-uncertain)")

		// -r1 ebuild and its md5-cache must be removed; -r2 must remain
		_, statR1 := os.Stat(filepath.Join(pkgDir, "mytool-bin-1.0.0-r1.ebuild"))
		require.True(t, os.IsNotExist(statR1), "older revision -r1 must be removed")
		_, statR2 := os.Stat(filepath.Join(pkgDir, "mytool-bin-1.0.0-r2.ebuild"))
		require.NoError(t, statR2, "superseding revision -r2 must remain")

		_, statCacheR1 := os.Stat(filepath.Join(md5CacheCatDir, "mytool-bin-1.0.0-r1"))
		require.True(t, os.IsNotExist(statCacheR1), "older revision -r1 md5-cache must be removed")
		_, statCacheR2 := os.Stat(filepath.Join(md5CacheCatDir, "mytool-bin-1.0.0-r2"))
		require.NoError(t, statCacheR2, "superseding revision -r2 md5-cache must remain")

		// Manifest must retain shared (${P}, ${PV}) and -r2 (${PVR}, ${PF}) distfiles, and drop -r1 (${PVR}, ${PF})
		updatedManifestBytes, err := os.ReadFile(filepath.Join(pkgDir, "Manifest"))
		require.NoError(t, err)
		updatedManifest := string(updatedManifestBytes)
		require.Contains(t, updatedManifest, "DIST mytool-bin-1.0.0.tar.gz ", "shared ${P} distfile must survive")
		require.Contains(t, updatedManifest, "DIST 1.0.0-shared.tar.gz ", "shared ${PV} distfile must survive")
		require.Contains(t, updatedManifest, "DIST 1.0.0-r2.patch ", "${PVR} distfile for -r2 must survive")
		require.Contains(t, updatedManifest, "DIST mytool-bin-1.0.0-r2.sig ", "${PF} distfile for -r2 must survive")
		require.NotContains(t, updatedManifest, "1.0.0-r1.patch", "obsolete ${PVR} distfile for -r1 must be removed")
		require.NotContains(t, updatedManifest, "mytool-bin-1.0.0-r1.sig", "obsolete ${PF} distfile for -r1 must be removed")

		// Strict lint must pass
		lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", ".", "app-admin/mytool-bin")
		lintCmd.Dir = overlayDir
		lintOut, err := lintCmd.CombinedOutput()
		require.NoError(t, err, "real g2 lint must pass: %s", string(lintOut))
		require.NotContains(t, string(lintOut), "[Error]")
	})

	t.Run("EclassRevisionedAppImage", func(t *testing.T) {
		overlayDir, cleanup := setupMultiMasterG2Overlay(t, "gentoo guru hyproverlay")
		defer cleanup()

		pkgDir := filepath.Join(overlayDir, "app-misc", "flutter-google-datastore-appimage")
		require.NoError(t, os.MkdirAll(pkgDir, 0755))

		ebuildHeader := `# Copyright 2026 Gentoo Authors
# Distributed under the terms of the GNU General Public License v2

EAPI=8

inherit xdg-utils

DESCRIPTION="Flutter Google Datastore AppImage"
HOMEPAGE="https://github.com/arran4/flutter-google-datastore"
SRC_URI="https://github.com/arran4/flutter-google-datastore/releases/download/v${PV}/flutter_google_datastore-v${PV}-linux.AppImage -> ${P}-flutter_google_datastore-${PV}-linux.AppImage"
LICENSE="AGPL-3"
SLOT="0"
KEYWORDS="~amd64"
`
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "flutter-google-datastore-appimage-0.1.35.ebuild"), []byte(ebuildHeader), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "flutter-google-datastore-appimage-0.1.35-r1.ebuild"), []byte(ebuildHeader), 0644))

		manifest0135 := `DIST flutter-google-datastore-appimage-0.1.35-flutter_google_datastore-0.1.35-linux.AppImage 47 BLAKE2B a3087d782d9437391d04700c0d97e0db28eb4767654a50d08e2c5920d00016a1504dfd76f34a40000645ffbeb0410170462432f1a04bc704800a88bd165ca852 SHA512 c643c3335df4549bed685f3f58e6970c513cacf6b9f8ba244bb64379f90022e2f1b102eeb9ea7a8b186c08a98c6561c411f9b644ef8abbd61e3c0eed116c5472
`
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte(manifest0135), 0644))

		metadataXML := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE pkgmetadata SYSTEM "https://www.gentoo.org/dtd/metadata.dtd">
<pkgmetadata>
	<maintainer type="person">
		<email>test@example.com</email>
		<name>Test</name>
	</maintainer>
</pkgmetadata>
`
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "metadata.xml"), []byte(metadataXML), 0644))

		configString := `Type Github AppImage Release
GithubProjectUrl https://github.com/arran4/flutter-google-datastore
EbuildName flutter-google-datastore-appimage
Category app-misc
Description Flutter Google Datastore AppImage
Homepage https://github.com/arran4/flutter-google-datastore
License AGPL-3
Binary amd64=>flutter_google_datastore-${TAG}-linux.AppImage > flutter-google-datastore.AppImage
`
		configs, err := ParseInputConfigReader(strings.NewReader(configString))
		require.NoError(t, err)
		tmpls, err := ParseWorkflowTemplates()
		require.NoError(t, err)
		err = configs[0].GenerateGithubWorkflow("test.config", time.Now(), tmpls, overlayDir, "1.0.0")
		require.NoError(t, err)

		yamlPath := filepath.Join(overlayDir, "app-misc-flutter-google-datastore-appimage-update.yaml")
		yamlData, err := os.ReadFile(yamlPath)
		require.NoError(t, err)
		var workflow map[string]any
		require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

		steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
		var dedupScript string
		for _, s := range steps {
			step := s.(map[string]any)
			if step["name"] == "Deduplicate ebuilds" {
				dedupScript = resolveWorkflowEnv(step["run"].(string), workflow)
			}
		}
		require.NotEmpty(t, dedupScript)

		dedupCmd := exec.Command("bash", "-c", "set -euo pipefail\n"+dedupScript)
		dedupCmd.Dir = overlayDir
		dedupOut, err := dedupCmd.CombinedOutput()
		require.NoError(t, err, "Deduplicate ebuilds step must succeed: %s", string(dedupOut))

		_, stat0135 := os.Stat(filepath.Join(pkgDir, "flutter-google-datastore-appimage-0.1.35.ebuild"))
		require.NoError(t, stat0135, "older revision must remain when inherited SRC_URI is uncertain")
		require.Contains(t, string(dedupOut), "deferred (source-uncertain)")
		manifestAfter, err := os.ReadFile(filepath.Join(pkgDir, "Manifest"))
		require.NoError(t, err)
		require.Equal(t, manifest0135, string(manifestAfter), "deferred package Manifest must remain byte-identical")
		_, stat0135r1 := os.Stat(filepath.Join(pkgDir, "flutter-google-datastore-appimage-0.1.35-r1.ebuild"))
		require.NoError(t, stat0135r1, "superseding revision 0.1.35-r1 must remain")

		lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", ".", "app-misc/flutter-google-datastore-appimage")
		lintCmd.Dir = overlayDir
		lintOut, err := lintCmd.CombinedOutput()
		require.NoError(t, err, "real g2 lint must pass: %s", string(lintOut))
		require.NotContains(t, string(lintOut), "[Error]")
	})
}

// TestIssue1034_Scenario4_PartialFailure_RollsBack verifies transactional protection:
// if deduplication fails midway, the package directory is restored to its exact pre-deduplication state.
func TestIssue1034_Scenario4_PartialFailure_RollsBack(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	pkgDir := filepath.Join(overlayDir, "app-admin", "mytool-bin")
	require.NoError(t, os.MkdirAll(pkgDir, 0755))
	testContent := "EAPI=8\n# original ebuild\n"
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "mytool-bin-1.0.0.ebuild"), []byte(testContent), 0644))

	// Pre-seed md5-cache entry
	md5CacheCatDir := filepath.Join(overlayDir, "metadata", "md5-cache", "app-admin")
	require.NoError(t, os.MkdirAll(md5CacheCatDir, 0755))
	cacheContent := "EAPI=8\n_md5_=orig100\n"
	cachePath := filepath.Join(md5CacheCatDir, "mytool-bin-1.0.0")
	require.NoError(t, os.WriteFile(cachePath, []byte(cacheContent), 0644))

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	// Mock g2 ebuild deduplicate to fail after deleting both ebuild and md5-cache
	g2Mock := filepath.Join(binDir, "g2")
	mockScript := `#!/bin/sh
if [ "$1" = "ebuild" ] && [ "$2" = "deduplicate" ]; then
    rm -f "$3"/*.ebuild
    rm -f ./metadata/md5-cache/app-admin/mytool-bin-1.0.0
    echo "Simulated fatal deduplication crash" >&2
    exit 42
fi
exec /home/user/.local/bin/g2 "$@"
`
	require.NoError(t, os.WriteFile(g2Mock, []byte(mockScript), 0755))

	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/myorg/mytool
EbuildName mytool-bin
Category app-admin
Description Developer utility tool
Homepage https://myorg.github.io/mytool
License MIT
Binary amd64=>mytool-${TAG}-linux-amd64.tar.gz > mytool > mytool
`
	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	err = configs[0].GenerateGithubWorkflow("test.config", time.Now(), tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-admin-mytool-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)
	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var dedupScript string
	for _, s := range steps {
		step := s.(map[string]any)
		if step["name"] == "Deduplicate ebuilds" {
			dedupScript = resolveWorkflowEnv(step["run"].(string), workflow)
		}
	}
	require.NotEmpty(t, dedupScript)

	dedupCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+dedupScript)
	dedupCmd.Dir = overlayDir
	dedupOut, err := dedupCmd.CombinedOutput()
	require.Error(t, err, "deduplicate step must fail when g2 crashes")
	require.Contains(t, string(dedupOut), "Simulated fatal deduplication crash")

	// Transactional invariant: the deleted ebuild and md5-cache entry were restored!
	restoredContent, err := os.ReadFile(filepath.Join(pkgDir, "mytool-bin-1.0.0.ebuild"))
	require.NoError(t, err, "mytool-bin-1.0.0.ebuild must be restored after partial failure")
	require.Equal(t, testContent, string(restoredContent))
	restoredCache, err := os.ReadFile(cachePath)
	require.NoError(t, err, "mytool-bin-1.0.0 md5-cache entry must be restored after partial failure")
	require.Equal(t, cacheContent, string(restoredCache))
}

// TestIssue1034_Scenario4b_ManifestVerifyFailure_RollsBackAndFailsClosed verifies that if
// g2 manifest verify exits non-zero (command/parse/filesystem error), the workflow fails closed
// and restores both the package directory and metadata/md5-cache entries.
func TestIssue1034_Scenario4b_ManifestVerifyFailure_RollsBackAndFailsClosed(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	pkgDir := filepath.Join(overlayDir, "app-admin", "mytool-bin")
	require.NoError(t, os.MkdirAll(pkgDir, 0755))
	oldEbuild := "EAPI=8\n# 1.0.0\n"
	newEbuild := "EAPI=8\n# 1.1.0\n"
	origManifest := "DIST mytool-1.0.0.tar.gz 10 BLAKE2B 00 SHA512 00\nDIST mytool-1.1.0.tar.gz 10 BLAKE2B 00 SHA512 00\n"
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "mytool-bin-1.0.0.ebuild"), []byte(oldEbuild), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "mytool-bin-1.1.0.ebuild"), []byte(newEbuild), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte(origManifest), 0644))

	md5CacheCatDir := filepath.Join(overlayDir, "metadata", "md5-cache", "app-admin")
	require.NoError(t, os.MkdirAll(md5CacheCatDir, 0755))
	oldCache := "EAPI=8\n_md5_=cache100\n"
	newCache := "EAPI=8\n_md5_=cache110\n"
	require.NoError(t, os.WriteFile(filepath.Join(md5CacheCatDir, "mytool-bin-1.0.0"), []byte(oldCache), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(md5CacheCatDir, "mytool-bin-1.1.0"), []byte(newCache), 0644))

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	// Mock g2: deduplicate removes 1.0.0 ebuild & cache, then manifest verify fails with non-zero exit code 23
	g2Mock := filepath.Join(binDir, "g2")
	mockScript := `#!/bin/sh
if [ "$1" = "ebuild" ] && [ "$2" = "deduplicate" ]; then
    rm -f "$3/mytool-bin-1.0.0.ebuild"
    rm -f ./metadata/md5-cache/app-admin/mytool-bin-1.0.0
    exit 0
fi
if [ "$1" = "manifest" ] && [ "$2" = "verify" ]; then
    echo "generate error: verify manifest: simulated parse/IO failure" >&2
    exit 23
fi
exec /home/user/.local/bin/g2 "$@"
`
	require.NoError(t, os.WriteFile(g2Mock, []byte(mockScript), 0755))

	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/myorg/mytool
EbuildName mytool-bin
Category app-admin
Description Developer utility tool
Homepage https://myorg.github.io/mytool
License MIT
Binary amd64=>mytool-${TAG}-linux-amd64.tar.gz > mytool > mytool
`
	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	err = configs[0].GenerateGithubWorkflow("test.config", time.Now(), tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-admin-mytool-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)
	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var dedupScript string
	for _, s := range steps {
		step := s.(map[string]any)
		if step["name"] == "Deduplicate ebuilds" {
			dedupScript = resolveWorkflowEnv(step["run"].(string), workflow)
		}
	}
	require.NotEmpty(t, dedupScript)

	dedupCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+dedupScript)
	dedupCmd.Dir = overlayDir
	dedupOut, err := dedupCmd.CombinedOutput()
	require.Error(t, err, "deduplicate step must fail closed when g2 manifest verify exits non-zero")
	require.Contains(t, string(dedupOut), "simulated parse/IO failure")

	// Transactional invariant: 1.0.0 ebuild, Manifest, and 1.0.0 md5-cache must all be restored!
	restored100, err := os.ReadFile(filepath.Join(pkgDir, "mytool-bin-1.0.0.ebuild"))
	require.NoError(t, err, "mytool-bin-1.0.0.ebuild must be restored when manifest verify fails")
	require.Equal(t, oldEbuild, string(restored100))

	restoredManifest, err := os.ReadFile(filepath.Join(pkgDir, "Manifest"))
	require.NoError(t, err)
	require.Equal(t, origManifest, string(restoredManifest))

	restoredCache100, err := os.ReadFile(filepath.Join(md5CacheCatDir, "mytool-bin-1.0.0"))
	require.NoError(t, err, "mytool-bin-1.0.0 md5-cache must be restored when manifest verify fails")
	require.Equal(t, oldCache, string(restoredCache100))
}

// TestIssue1034_Scenario5_NoChangeUpstream_PreservesPackage verifies that when upstream has no new releases,
// the package directory is preserved untouched and passes strict lint.
func TestIssue1034_Scenario5_NoChangeUpstream_PreservesPackage(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()

	tarData := createTarGzFixture(t, []string{"mytool", "README.md", "LICENSE"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(tarData)
	}))
	defer server.Close()

	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/myorg/mytool
EbuildName mytool-bin
Category app-admin
Description Developer utility tool
Homepage https://myorg.github.io/mytool
License MIT
Binary amd64=>mytool-${TAG}-linux-amd64.tar.gz > mytool > mytool
`
	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	err = configs[0].GenerateGithubWorkflow("test.config", time.Now(), tmpls, overlayDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(overlayDir, "app-admin-mytool-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)
	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	stepMap := make(map[string]map[string]any)
	for _, s := range steps {
		step := s.(map[string]any)
		if name, ok := step["name"].(string); ok {
			stepMap[name] = step
		}
	}

	binDir := filepath.Join(overlayDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	// Upstream returns version v1.0.0
	ghMock := filepath.Join(binDir, "gh")
	require.NoError(t, os.WriteFile(ghMock, []byte("#!/bin/sh\necho 'v1.0.0'\n"), 0755))

	githubOutput := filepath.Join(overlayDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(overlayDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	processStep := stepMap["Process each release"]
	processScript := processStep["run"].(string)
	resolvedProcess := resolveWorkflowEnv(processScript, workflow)
	resolvedProcess = strings.ReplaceAll(resolvedProcess, "https://github.com/myorg/mytool/releases/download/${tag}/", server.URL+"/")

	// First pass generates 1.0.0
	cmd1 := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=mytool-bin\nPV=1.0.0\nset -euo pipefail\n"+resolvedProcess)
	cmd1.Dir = overlayDir
	cmd1.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd1.Env = append(cmd1.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	procOut1, err := cmd1.CombinedOutput()
	require.NoError(t, err, "First process pass should generate ebuild: %s", string(procOut1))

	firstOutput, err := os.ReadFile(githubOutput)
	require.NoError(t, err)
	require.Equal(t, "generated_tag=v1.0.0\n", string(firstOutput))
	require.NoError(t, os.WriteFile(githubOutput, nil, 0644))

	// Second pass with the same upstream tag must not emit a publication tag.
	cmd2 := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=mytool-bin\nPV=1.0.0\nset -euo pipefail\n"+resolvedProcess)
	cmd2.Dir = overlayDir
	cmd2.Env = append(os.Environ(),
		"RUNNER_TEMP="+overlayDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	if envMap, ok := processStep["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				cmd2.Env = append(cmd2.Env, fmt.Sprintf("%s=%s", k, s))
			}
		}
	}
	procOut2, err := cmd2.CombinedOutput()
	require.NoError(t, err, "Second process pass should detect match: %s", string(procOut2))
	secondOutput, err := os.ReadFile(githubOutput)
	require.NoError(t, err)
	require.Empty(t, secondOutput)

	// Deduplicate runs and keeps 1.0.0 intact
	dedupStep := stepMap["Deduplicate ebuilds"]
	dedupScript := resolveWorkflowEnv(dedupStep["run"].(string), workflow)
	dedupCmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+dedupScript)
	dedupCmd.Dir = overlayDir
	dedupOut, err := dedupCmd.CombinedOutput()
	require.NoError(t, err, "Deduplicate ebuilds step must succeed: %s", string(dedupOut))

	pkgDir := filepath.Join(overlayDir, "app-admin", "mytool-bin")
	_, stat100 := os.Stat(filepath.Join(pkgDir, "mytool-bin-1.0.0.ebuild"))
	require.NoError(t, stat100, "1.0.0 ebuild must remain intact")

	// Lint passes
	lintCmd := exec.Command("g2", "lint", "-fail-severity", "error", ".", "app-admin/mytool-bin")
	lintCmd.Dir = overlayDir
	lintOut, err := lintCmd.CombinedOutput()
	require.NoError(t, err, "real g2 lint must pass: %s", string(lintOut))
	require.NotContains(t, string(lintOut), "[Error]")
}

// Web AppImage discovers its URL in a separate workflow step. Its publication
// gate must use generation success, not the mere existence of a discovered URL.
func TestRealG2_WebAppImageRequiredAsset(t *testing.T) {
	verifyG2Available(t)
	overlayDir, cleanup := setupHermeticG2Overlay(t)
	defer cleanup()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "2.0.0") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("AppImage fixture"))
	}))
	defer server.Close()
	config := fmt.Sprintf(`Type Web AppImage
DownloadPageUrl https://example.org/downloads/
CustomVersionSource echo 1.0.0
CustomDownloadUrl %s/example-${version}.AppImage
EbuildName example-appimage
Category app-misc
Description Example AppImage
Homepage https://example.org/
License MIT
Binary amd64=>example-${VERSION}.AppImage > example.AppImage
`, server.URL)
	configs, err := ParseInputConfigReader(strings.NewReader(config))
	require.NoError(t, err)
	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	require.NoError(t, configs[0].GenerateGithubWorkflow("test.config", time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC), tmpls, overlayDir, "1.0.0"))
	data, err := os.ReadFile(filepath.Join(overlayDir, "app-misc-example-appimage-update.yaml"))
	require.NoError(t, err)
	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(data, &workflow))
	steps := workflow["jobs"].(map[string]any)["fetch-latest"].(map[string]any)["steps"].([]any)
	var script string
	var env map[string]any
	for _, raw := range steps {
		step := raw.(map[string]any)
		if step["name"] == "Update ebuild" {
			require.Equal(t, "process_releases", step["id"])
			script = resolveWorkflowEnv(step["run"].(string), workflow)
			env = step["env"].(map[string]any)
		}
		if step["name"] == "Commit and push changes" {
			require.Equal(t, "steps.process_releases.outputs.generated_tag", step["if"])
		}
	}
	require.NotEmpty(t, script)
	githubOutput := filepath.Join(overlayDir, "github_output")
	baseEnv := append(os.Environ(), "GITHUB_OUTPUT="+githubOutput, "RUNNER_TEMP="+overlayDir)
	for k, v := range env {
		baseEnv = append(baseEnv, fmt.Sprintf("%s=%v", k, v))
	}
	run := func(version string, wantError bool) {
		t.Helper()
		require.NoError(t, os.WriteFile(githubOutput, nil, 0644))
		cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+script)
		cmd.Dir = overlayDir
		cmd.Env = append(append([]string{}, baseEnv...), "version="+version, "appimage_extension=AppImage", "appimage_url="+server.URL+"/example-"+version+".AppImage")
		out, err := cmd.CombinedOutput()
		if wantError {
			require.Error(t, err, "%s", out)
			require.Contains(t, string(out), "FAILED_RELEASE_ASSET:")
		} else {
			require.NoError(t, err, "%s", out)
		}
		result, err := os.ReadFile(githubOutput)
		require.NoError(t, err)
		if wantError {
			require.Empty(t, result)
		}
	}
	run("1.0.0", false)
	result, err := os.ReadFile(githubOutput)
	require.NoError(t, err)
	require.Equal(t, "generated_tag=1.0.0\n", string(result))
	pkgDir := filepath.Join(overlayDir, "app-misc", "example-appimage")
	before := snapshotGeneratedPackage(t, pkgDir)
	run("1.0.0", false)
	result, err = os.ReadFile(githubOutput)
	require.NoError(t, err)
	require.Empty(t, result)
	run("2.0.0", true)
	require.Equal(t, before, snapshotGeneratedPackage(t, pkgDir))
}
