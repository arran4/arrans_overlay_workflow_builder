package arrans_overlay_workflow_builder

import (
	"bytes"
	"fmt"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIssue172MetadataWidth(t *testing.T) {
	tempDir, cleanup := setupHermeticEnvironment(t)
	defer cleanup()

	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/test/test
EbuildName test-bin
Category app-admin
Description An extremely long description that will definitely exceed the eighty character limit that we have set for ebuilds to ensure they wrap correctly
Homepage https://www.test.io/
License MIT License
Binary amd64=>test-${TAG}-linux-amd64-very-long-asset-name > test > test
Binary arm64=>test-${TAG}-linux-arm64-very-long-asset-name > test > test
`
	inputConfigs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	ic := inputConfigs[0]

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	err = ic.GenerateGithubWorkflow("test.config", time.Now(), tmpls, tempDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(tempDir, "app-admin-test-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	err = yaml.Unmarshal(yamlData, &workflow)
	require.NoError(t, err)

	jobs := workflow["jobs"].(map[string]any)
	job := jobs["check-and-create-ebuild"].(map[string]any)
	steps := job["steps"].([]any)

	var script string
	for _, stepItem := range steps {
		step := stepItem.(map[string]any)
		if step["name"] == "Process each release" {
			script = step["run"].(string)
			break
		}
	}
	require.NotEmpty(t, script, "Process each release step not found")

	script = resolveGithubEnvForPackage(script, "app-admin", "test-bin")

	script = strings.ReplaceAll(script, "${{ env.workflow_filename }}", "test.yml")
	binDir := filepath.Join(tempDir, "bin")
	mockCommand(t, binDir, "g2", "#!/bin/bash\nif [[ \"$1\" == \"ebuild\" && \"$2\" == \"next-revision\" ]]; then echo \"${@: -1}\"; fi\n")
	mockCommand(t, binDir, "gh", "#!/bin/bash\necho v1.0.0\n")
	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=test-bin\nPV=1.0.0\nset -euo pipefail\n"+script)
	cmd.Dir = tempDir
	cmd.Env = append(os.Environ(),
		"DESCRIPTION=123456789012345678901234567890123456789012345678901234567890123${P}",
	)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "generated workflow failed:\n%s", string(output))

	ebuildPath := filepath.Join(tempDir, "app-admin", "test-bin", "test-bin-1.0.0.ebuild")
	ebuildContent, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)

	lines := strings.Split(string(ebuildContent), "\n")
	assertIssue172Widths(t, lines)
	// Preserve a literal ${P} expansion even in a long scalar DESCRIPTION.
	got := evalIssue172Field(t, lines, "DESCRIPTION", "P=test-bin")
	require.Equal(t, "123456789012345678901234567890123456789012345678901234567890123test-bin", got)
}

func TestIssue172GithubAppImageRDEPENDWidthAndSemantics(t *testing.T) {
	tempDir, cleanup := setupHermeticEnvironment(t)
	defer cleanup()

	// Deliberately unsorted, with a duplicate, to exercise canonical output.
	dependencies := []string{
		"sys-libs/zlib",
		"dev-libs/openssl",
		"media-libs/fontconfig",
		"dev-libs/glib",
		"x11-libs/libxcb",
		"media-libs/freetype",
		"dev-libs/libxml2",
		"x11-libs/libXrender",
		"x11-libs/libXext",
		"x11-libs/libX11",
		"dev-libs/glib",
	}
	configString := `Type Github AppImage Release
GithubProjectUrl https://github.com/test/test
EbuildName test-appimage
Category app-admin
Description Test AppImage
Homepage https://www.test.io/
License MIT
ProgramName testapp
Dependencies ` + strings.Join(dependencies, " ") + `
Binary amd64=>test-${TAG}.AppImage > test.AppImage
`
	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	err = configs[0].GenerateGithubWorkflow(
		"test.config",
		time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC),
		tmpls,
		tempDir,
		"1.0.0",
	)
	require.NoError(t, err)

	yamlData, err := os.ReadFile(filepath.Join(tempDir, "app-admin-test-appimage-update.yaml"))
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))
	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var script string
	for _, item := range steps {
		step := item.(map[string]any)
		if step["name"] == "Process each release" {
			script = step["run"].(string)
			break
		}
	}
	require.NotEmpty(t, script)

	script = resolveGithubEnvForPackage(script, "app-admin", "test-appimage")
	script = strings.ReplaceAll(script, "${{ env.testapp_release_name_amd64 }}", "test-${tag}.AppImage")
	script = strings.ReplaceAll(script, "${{ env.testapp_appimage_installed_name }}", "test.AppImage")
	script = strings.ReplaceAll(script, "${{ env.workflow_filename }}", "test.yml")

	cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+script)
	cmd.Dir = tempDir
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "generated AppImage workflow failed:\n%s", string(output))

	ebuildData, err := os.ReadFile(filepath.Join(tempDir, "app-admin", "test-appimage", "test-appimage-1.0.0.ebuild"))
	require.NoError(t, err)
	lines := strings.Split(string(ebuildData), "\n")
	assertIssue172Widths(t, lines)

	got := evalIssue172Field(t, lines, "RDEPEND", "")

	// The generator sorts and deduplicates AppImage dependencies. Assert the
	// explicit canonical result independently of the input fixture and helper.
	want := "sys-fs/fuse:0 dev-libs/glib dev-libs/libxml2 dev-libs/openssl" +
		" media-libs/fontconfig media-libs/freetype sys-libs/zlib" +
		" x11-libs/libX11 x11-libs/libXext x11-libs/libXrender x11-libs/libxcb"
	require.Equal(t, strings.Fields(want), strings.Fields(got),
		"AppImage RDEPEND must preserve canonical dependency order")
}

func TestIssue172GithubCmakeDependencyWidthAndSemantics(t *testing.T) {
	tempDir, cleanup := setupHermeticEnvironment(t)
	defer cleanup()

	binDir := filepath.Join(tempDir, "bin")
	mockCommand(t, binDir, "curl", `#!/bin/bash
cat <<'CM'
find_package(Qt6 REQUIRED COMPONENTS Core Gui Widgets Test Svg)
find_package(KF6 REQUIRED COMPONENTS Config CoreAddons I18n WidgetsAddons)
CM
`)

	configString := `Type Github Cmake Release
GithubProjectUrl https://github.com/test/test
EbuildName test-cmake
Category app-admin
Description Test CMake package
Homepage https://www.test.io/
License MIT
`
	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	err = configs[0].GenerateGithubWorkflow(
		"test.config",
		time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC),
		tmpls,
		tempDir,
		"1.0.0",
	)
	require.NoError(t, err)

	yamlData, err := os.ReadFile(filepath.Join(tempDir, "app-admin-test-cmake-update.yaml"))
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))
	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var script string
	for _, item := range steps {
		step := item.(map[string]any)
		if step["name"] == "Process each release" {
			script = step["run"].(string)
			break
		}
	}
	require.NotEmpty(t, script)

	script = resolveGithubEnvForPackage(script, "app-admin", "test-cmake")
	script = strings.ReplaceAll(script, "${{ env.workflow_filename }}", "test.yml")
	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nset -euo pipefail\n"+script)
	cmd.Dir = tempDir
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "generated CMake workflow failed:\n%s", string(output))

	ebuildData, err := os.ReadFile(filepath.Join(tempDir, "app-admin", "test-cmake", "test-cmake-1.0.0.ebuild"))
	require.NoError(t, err)
	lines := strings.Split(string(ebuildData), "\n")
	assertIssue172Widths(t, lines)

	assignments := metadataAssignmentLines(t, lines, "DEPEND", "RDEPEND", "BDEPEND")

	evalScript := strings.Join(assignments, "\n") + `
printf '%s\0%s\0%s' "$DEPEND" "$RDEPEND" "$BDEPEND"
`
	evalCmd := exec.Command("bash", "-c", evalScript)
	evaluated, err := evalCmd.Output()
	require.NoError(t, err)
	parts := strings.Split(string(evaluated), "\x00")
	require.Len(t, parts, 3)

	wantDepend := " dev-qt/qtbase:6[,core,gui,widgets] dev-qt/qtsvg:6" +
		" kde-frameworks/kconfig:6 kde-frameworks/kcoreaddons:6" +
		" kde-frameworks/ki18n:6 kde-frameworks/kwidgetsaddons:6"
	wantBDepend := "virtual/pkgconfig kde-frameworks/extra-cmake-modules:0 dev-qt/qttools:6[linguist]"

	require.Equal(t, strings.Fields(wantDepend), strings.Fields(parts[0]))
	require.Equal(t, parts[0], parts[1], "RDEPEND must evaluate to DEPEND")
	require.Equal(t, strings.Fields(wantBDepend), strings.Fields(parts[2]))
}

// Count double quotes that are not escaped. Generated metadata consists of
// one double-quoted assignment, possibly spanning several physical lines.
// Evaluate the actual Bash syntax, rather than reimplementing its expansion.
func unescapedDoubleQuotes(line string) int {
	n, slashes := 0, 0
	for _, r := range line {
		if r == '\\' {
			slashes++
			continue
		}
		if r == '"' && slashes%2 == 0 {
			n++
		}
		slashes = 0
	}
	return n
}

func metadataAssignmentLines(t *testing.T, lines []string, names ...string) []string {
	t.Helper()
	seen := map[string]int{}
	var out []string
	open := false
	for _, line := range lines {
		if open {
			out = append(out, line)
			open = unescapedDoubleQuotes(line)%2 == 0
			continue
		}
		for _, name := range names {
			require.False(t, strings.HasPrefix(line, name+"+="), "generated metadata must not append: %s", line)
			if strings.HasPrefix(line, name+"=") {
				seen[name]++
				out = append(out, line)
				open = unescapedDoubleQuotes(line)%2 != 0
				break
			}
		}
	}
	require.False(t, open, "unclosed generated metadata assignment")
	for _, name := range names {
		require.Equal(t, 1, seen[name], "exactly one assignment for %s", name)
	}
	return out
}

func metadataList(name string) bool {
	switch name {
	case "HOMEPAGE", "SRC_URI", "LICENSE", "KEYWORDS", "IUSE", "REQUIRED_USE", "DEPEND", "RDEPEND", "BDEPEND", "PDEPEND", "IDEPEND":
		return true
	}
	return false
}

func widthPositions(line string) int {
	width := 0
	for _, r := range line {
		if r == '\t' {
			width += 4
		} else {
			width++
		}
	}
	return width
}

func assertIssue172Widths(t *testing.T, lines []string) {
	t.Helper()
	metadata := ""
	for i, line := range lines {
		// Do not accidentally exempt shell/body lines: only a known metadata
		// block or a complete scalar assignment can have an unavoidable width.
		if metadata == "" {
			name, _, ok := strings.Cut(line, "=")
			if ok && metadataList(name) && unescapedDoubleQuotes(line)%2 != 0 {
				metadata = name
			}
		}
		if widthPositions(line) > 80 {
			require.Truef(t, unavoidableMetadataWidth(line, metadata), "ebuild line %d exceeds 80 positions: %q", i+1, line)
		}
		if metadata != "" && unescapedDoubleQuotes(line)%2 != 0 && !strings.HasPrefix(line, metadata+"=") {
			metadata = ""
		}
	}
}

func unavoidableMetadataWidth(line, listField string) bool {
	if strings.HasPrefix(line, `DESCRIPTION="`) && strings.HasSuffix(line, `"`) && unescapedDoubleQuotes(line) == 2 {
		// DESCRIPTION is a scalar, with no safe newline/indentation
		// semantics; preserve it as an ordinary assignment.
		return widthPositions(line) > 80
	}
	if !metadataList(listField) || !strings.HasPrefix(line, "\t") {
		return false
	}
	// Long indivisible token on its own line. No exemption for URL+rename,
	// unrelated commands, or multiple tokens that should have been wrapped.
	fields := strings.Fields(line)
	return len(fields) == 1 && widthPositions(line) > 80
}

func evalIssue172Field(t *testing.T, lines []string, name, preamble string) string {
	t.Helper()
	assignments := metadataAssignmentLines(t, lines, name)
	script := preamble + "\n" + strings.Join(assignments, "\n") + "\nprintf '%s' \"$" + name + "\""
	cmd := exec.Command("bash", "-c", script)
	output, err := cmd.Output()
	require.NoError(t, err)
	value := string(output)
	if !metadataList(name) {
		require.NotContains(t, value, "\n")
		require.NotContains(t, value, "\t")
	}
	return value
}

func TestIssue172AdversarialMetadataEscaping(t *testing.T) {
	tempDir, cleanup := setupHermeticEnvironment(t)
	defer cleanup()

	canaryFile1 := filepath.Join(tempDir, "should_not_exist_subshell")
	canaryFile2 := filepath.Join(tempDir, "should_not_exist_backticks")

	adversarialInput := fmt.Sprintf(
		`Package ${P}-${PV} with "double quotes", 'single quotes', \backslashes\, $(touch %s), `+"`touch %s`"+`, $SECRET_KEY and very-long-unbroken-token-that-exceeds-width-boundaries-01234567890123456789`,
		canaryFile1, canaryFile2,
	)

	configString := fmt.Sprintf(`Type Github Binary Release
GithubProjectUrl https://github.com/test/test
EbuildName test-bin
Category app-admin
Description %s
Homepage https://www.test.io/
License MIT
Binary amd64=>test-${TAG}-linux-amd64 > test > test
`, adversarialInput)

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	err = configs[0].GenerateGithubWorkflow("test.config", time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC), tmpls, tempDir, "1.0.0")
	require.NoError(t, err)

	yamlPath := filepath.Join(tempDir, "app-admin-test-bin-update.yaml")
	yamlData, err := os.ReadFile(yamlPath)
	require.NoError(t, err)

	var workflow map[string]any
	require.NoError(t, yaml.Unmarshal(yamlData, &workflow))

	steps := workflow["jobs"].(map[string]any)["check-and-create-ebuild"].(map[string]any)["steps"].([]any)
	var script string
	var stepEnvMap map[string]any
	for _, item := range steps {
		step := item.(map[string]any)
		if step["name"] == "Process each release" {
			script = step["run"].(string)
			if envVal, ok := step["env"].(map[string]any); ok {
				stepEnvMap = envVal
			}
			break
		}
	}
	require.NotEmpty(t, script)
	require.NotEmpty(t, stepEnvMap, "step env must be defined")
	require.Equal(t, adversarialInput, stepEnvMap["DESCRIPTION"], "step env DESCRIPTION must contain exact unmodified adversarial input")

	binDir := filepath.Join(tempDir, "bin")
	mockCommand(t, binDir, "g2", "#!/bin/bash\nif [[ \"$1\" == \"ebuild\" && \"$2\" == \"next-revision\" ]]; then echo \"${@: -1}\"; fi\nexit 0\n")
	mockCommand(t, binDir, "gh", "#!/bin/bash\necho v1.0.0\nexit 0\n")

	script = resolveGithubEnvForPackage(script, "app-admin", "test-bin")
	script = strings.ReplaceAll(script, "${{ env.workflow_filename }}", "test.yml")

	githubOutput := filepath.Join(tempDir, "github_output")
	_ = os.WriteFile(githubOutput, []byte(""), 0644)
	githubEnv := filepath.Join(tempDir, "github_env")
	_ = os.WriteFile(githubEnv, []byte(""), 0644)

	cmd := exec.Command("bash", "-c", "PATH="+binDir+":$PATH\nP=test-bin\nPV=1.0.0\nset -euo pipefail\n"+script)
	cmd.Dir = tempDir
	cmd.Env = append(os.Environ(),
		"RUNNER_TEMP="+tempDir,
		"GITHUB_OUTPUT="+githubOutput,
		"GITHUB_ENV="+githubEnv,
	)
	for k, v := range stepEnvMap {
		if s, ok := v.(string); ok {
			cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, s))
		}
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "execution failed: %s", string(out))

	// Assert canaries were NOT created (zero command execution)
	_, err1 := os.Stat(canaryFile1)
	require.True(t, os.IsNotExist(err1), "subshell command in metadata must NOT be executed: %s exists!", canaryFile1)
	_, err2 := os.Stat(canaryFile2)
	require.True(t, os.IsNotExist(err2), "backtick command in metadata must NOT be executed: %s exists!", canaryFile2)

	ebuildPath := filepath.Join(tempDir, "app-admin", "test-bin", "test-bin-1.0.0.ebuild")
	ebuildContent, err := os.ReadFile(ebuildPath)
	require.NoError(t, err)

	lines := strings.Split(string(ebuildContent), "\n")
	assertIssue172Widths(t, lines)

	// Evaluate with SECRET_KEY=leaked_value
	got := evalIssue172Field(t, lines, "DESCRIPTION", "SECRET_KEY=leaked_value\nP=test-bin\nPV=1.0.0")

	// Ensure SECRET_KEY was not expanded
	require.NotContains(t, got, "leaked_value")
	require.Contains(t, got, "$SECRET_KEY")

	// Ensure ${P} and ${PV} were expanded
	require.Contains(t, got, "Package test-bin-1.0.0 with")

	// Ensure quotes and escapes are preserved
	require.Contains(t, got, `"double quotes"`)
	require.Contains(t, got, `'single quotes'`)
	require.Contains(t, got, `\backslashes\`)
	require.Contains(t, got, fmt.Sprintf(`$(touch %s)`, canaryFile1))
	require.Contains(t, got, fmt.Sprintf("`touch %s`", canaryFile2))
}

func TestUnavoidableMetadataWidth(t *testing.T) {
	longURL := "https://example.org/" + strings.Repeat("a", 80)
	for _, tc := range []struct {
		line, field string
		exempt      bool
	}{
		{"\t" + longURL, "SRC_URI", true},
		{"\thttps://example.org/a", "SRC_URI", false},
		{`DESCRIPTION="` + longURL + `"`, "", true},
		{"\tamd64? ( " + longURL + " )", "SRC_URI", false},
		{"\t" + longURL + " -> target", "SRC_URI", false},
		{"\t" + longURL, "", false},
		{"\tlong-command " + longURL, "", false},
		{"  " + longURL, "SRC_URI", false},
	} {
		require.Equal(t, tc.exempt, unavoidableMetadataWidth(tc.line, tc.field), "%s", tc.line)
	}
}

// Exercise the exact shared template function with a representative
// three-architecture recipe, nested dependency conditions and an indivisible
// URI. Use Bash for both rendering and evaluation, never a synthetic parser.
func TestConventionalMetadataAssignments(t *testing.T) {
	tmpl, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	var helper bytes.Buffer
	require.NoError(t, tmpl.ExecuteTemplate(&helper, "metadata", nil))
	description := "  Yet another semantic version incrementor and tagger for git  "
	uriBase := "https://github.com/arran4/git-tag-inc/releases/download/v1.3.12/git-tag-inc_1.3.12_linux_"
	src := " amd64? (   " + uriBase + "amd64.tar.gz -> ${P}-git-tag-inc_${PV}_linux_amd64.tar.gz  ) arm? ( " +
		uriBase + "armv7.tar.gz -> ${P}-git-tag-inc_${PV}_linux_armv7.tar.gz ) arm64? ( " +
		uriBase + "arm64.tar.gz -> ${P}-git-tag-inc_${PV}_linux_arm64.tar.gz ) "
	deps := "doc? ( || ( >=app-doc/doxygen-1.9.8 dev-util/gi-docgen ) ) dev-libs/libxml2 dev-libs/openssl app-arch/zstd"
	cmd := exec.Command("bash", "-c", helper.String()+`
set -euo pipefail
emit_metadata_field DESCRIPTION "$1"
emit_metadata_field SRC_URI "$2"
emit_metadata_field LICENSE BSD
emit_metadata_field IUSE " doc"
emit_metadata_field KEYWORDS "~amd64 ~arm ~arm64"
emit_metadata_field REQUIRED_USE ""
emit_metadata_field RDEPEND "$3"
`, "metadata-fixture", description, src, deps)
	data, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", data)
	out := string(data)
	require.Contains(t, out, "DESCRIPTION=\""+description+"\"")
	require.Contains(t, out, "LICENSE=\"BSD\"")
	require.Contains(t, out, "IUSE=\"doc\"")
	require.Contains(t, out, "KEYWORDS=\"~amd64 ~arm ~arm64\"")
	require.Contains(t, out, "REQUIRED_USE=\"\"")
	require.Contains(t, out, "SRC_URI=\"\n\tamd64? (\n\t\t"+uriBase+"amd64.tar.gz\n")
	require.Contains(t, out, "\n\t\t-> ${P}-git-tag-inc_${PV}_linux_amd64.tar.gz\n\t)")
	require.Contains(t, out, "RDEPEND=\"\n\tdoc? (\n\t\t|| (\n")
	lines := strings.Split(out, "\n")
	assertIssue172Widths(t, lines)
	require.Equal(t, description, evalIssue172Field(t, lines, "DESCRIPTION", ""))
	require.Equal(t, strings.Fields(strings.NewReplacer("${P}", "git-tag-inc-bin-1.3.12", "${PV}", "1.3.12").Replace(src)), strings.Fields(evalIssue172Field(t, lines, "SRC_URI", "P=git-tag-inc-bin-1.3.12\nPV=1.3.12")))
	require.Equal(t, strings.Fields(deps), strings.Fields(evalIssue172Field(t, lines, "RDEPEND", "")))
	require.Equal(t, "doc", evalIssue172Field(t, lines, "IUSE", ""))
	require.Empty(t, evalIssue172Field(t, lines, "REQUIRED_USE", ""))
}
