package arrans_overlay_workflow_builder

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func resolveGithubEnvForPackage(script, category, packageName string) string {
	script = strings.ReplaceAll(script, "${{secrets.GITHUB_TOKEN}}", "test-token")
	script = strings.ReplaceAll(script, "${{ env.github_owner }}", "test")
	script = strings.ReplaceAll(script, "${{ env.github_repo }}", "test")
	script = strings.ReplaceAll(script, "${{ env.ecn }}", category)
	script = strings.ReplaceAll(script, "${{ env.epn }}", packageName)
	script = strings.ReplaceAll(script, "${{ env.description }}", "Test")
	script = strings.ReplaceAll(script, "${{ env.homepage }}", "https://www.test.io/")
	script = strings.ReplaceAll(script, "${{ env.keywords }}", "amd64")
	script = strings.ReplaceAll(script, "${{ env.workflow_filename }}", "test.yml")
	script = strings.ReplaceAll(script, "${{ github.server_url }}", "https://github.com")
	script = strings.ReplaceAll(script, "${{ github.repository }}", "test/test")
	script = strings.ReplaceAll(script, "${{ github.sha }}", "123456")
	script = strings.ReplaceAll(script, "${{ github.ref }}", "refs/heads/main")
	defaults := "export DESCRIPTION=\"${DESCRIPTION:-Test}\"\n" +
		"export HOMEPAGE=\"${HOMEPAGE:-https://www.test.io/}\"\n" +
		"export LICENSE=\"${LICENSE:-MIT}\"\n" +
		"export KEYWORDS=\"${KEYWORDS:-amd64}\"\n"
	return defaults + script
}

func resolveGithubEnv(script string) string {
	return resolveGithubEnvForPackage(script, "app-admin", "test-bin")
}

func mockCommand(t *testing.T, binDir string, name string, content string) {
	path := filepath.Join(binDir, name)
	// Physical-output tests stub only the native transport boundary: copy
	// the exact generated candidate, without recreating G2 revision/Manifest logic.
	// Real executable tests cover that logic separately.
	if name == "g2" {
		first, rest, _ := strings.Cut(content, "\n")
		content = first + `
if [[ "$1" == "package" && "$2" == "publish" ]]; then
    shift 2
    [[ "$1" == --repo && "$2" == . && "$3" == --atom && "$5" == --expected-base && "$6" == 0123456789012345678901234567890123456789 && "$7" == --branch && "$8" == main && "$9" == --remote && "${10}" == origin && "${11}" == --mode && "${12}" == push && "${13}" == --git-backend && "${14}" == git && "${15}" == --message ]] || exit 1
    printf 'publication transport fixture
'
    exit 0
fi
if [[ "$1" == "ebuild" && "$2" == "install" ]]; then
    shift 2
    [[ "$1" == --from && "$3" == --to && "$4" == . && "$5" == --atom && "$7" == --mode && "$8" == apply && "$9" == --cache-mode && "${10}" == none && "${11}" == --format && "${12}" == json ]] || exit 1
    cp -- "$2" "$6/${2##*/}" || exit 1
    if [[ -n "${RUNNER_TEMP:-}" ]]; then printf '%s\n' "$6/${2##*/}" >> "$RUNNER_TEMP/g2_install_log.txt"; fi
    printf '{"action":"create","status":"changed"}\n'
    exit 0
fi
` + rest
	}
	require.NoError(t, os.WriteFile(path, []byte(content), 0755))
}

func setupHermeticEnvironment(t *testing.T) (string, func()) {
	tempDir := t.TempDir()

	// Create a fake bin directory for stubbing commands
	binDir := filepath.Join(tempDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))

	// Prepend binDir to PATH
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", binDir+":"+origPath)

	// We need a fake $GITHUB_OUTPUT file
	githubOutput := filepath.Join(tempDir, "github_output.txt")
	t.Setenv("GITHUB_OUTPUT", githubOutput)
	t.Setenv("GITHUB_REPOSITORY", "test/test")
	t.Setenv("RUNNER_TEMP", tempDir)

	mockCommand(t, binDir, "gh", `#!/bin/bash
if [[ "$#" -eq 4 && "$1" == "api" && "$2" == "repos/test/test/releases" && "$3" == "--jq" && "$4" == '.[]? | select(type=="object" and has("tag_name")) | .tag_name' ]]; then
	echo 'v1.0.0'
	echo 'v2.0.0'
else
	echo "Unknown gh command: $@" >&2
	exit 1
fi
`)

	mockCommand(t, binDir, "g2", `#!/bin/bash
# minimal mock for g2
if [[ "$1" == "metadata" ]]; then
	echo "g2 metadata called"
	touch "${@: -1}"
elif [[ "$1" == "ebuild" && "$2" == "next-revision" ]]; then
	echo "1.0.0"
elif [[ "$1" == "ebuild" && "$2" == "deduplicate" ]]; then
	echo "g2 deduplicate called"
elif [[ "$1" == "cache" && "$2" == "generate" ]]; then
	echo "g2 cache generate called"
elif [[ "$1" == "manifest" && "$2" == "upsert-from-url" ]]; then
	echo "g2 manifest called"
	# Log invocation to a fixture file
	echo "$@" >> "${RUNNER_TEMP}/g2_manifest_log.txt"
elif [[ "$1" == "manifest" && "$2" == "verify" ]]; then
	echo "g2 manifest verify called"
else
	echo "Unknown g2 command: $@" >&2
	exit 1
fi
`)

	mockCommand(t, binDir, "git", `#!/bin/bash
if [[ "$1" == rev-parse && "$2" == HEAD ]]; then
    echo 0123456789012345678901234567890123456789
elif [[ "$1" == symbolic-ref && "$2" == --short && "$3" == HEAD ]]; then
    echo main
else
    echo "git called with: $@"
fi
`)

	mockCommand(t, binDir, "wget", `#!/bin/bash
echo "wget called with: $@"
`)

	return tempDir, func() {}
}

func TestSmokeEndToEndExecution_GithubBinary(t *testing.T) {
	tempDir, cleanup := setupHermeticEnvironment(t)
	defer cleanup()

	configString := `Type Github Binary Release
GithubProjectUrl https://github.com/test/test
EbuildName test-bin
Category app-admin
Description Test
Homepage https://www.test.io/
License MIT License
Binary amd64=>test-${TAG}-linux-amd64-very-long-asset-name > test > test
Binary arm64=>test-${TAG}-linux-arm64-very-long-asset-name > test > test
Symlink test=>/usr/bin/test
`
	inputConfigs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	ic := inputConfigs[0]

	templates, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	base := &GenerateGithubWorkflowBase{
		Version:     "1.0",
		InputConfig: ic,
		ConfigFile:  "test.config",
		Now:         time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC),
	}
	data := &GenerateGithubBinaryTemplateData{GenerateGithubWorkflowBase: base}

	var out bytes.Buffer
	err = templates.ExecuteTemplate(&out, "github-binary.tmpl", data)
	require.NoError(t, err)

	var workflow map[string]interface{}
	err = yaml.Unmarshal(out.Bytes(), &workflow)
	require.NoError(t, err)

	jobs := workflow["jobs"].(map[string]interface{})
	for jobName, jobInterface := range jobs {
		job := jobInterface.(map[string]interface{})
		steps := job["steps"].([]interface{})
		for _, stepInterface := range steps {
			step := stepInterface.(map[string]interface{})
			runScript, ok := step["run"].(string)
			if ok && runScript != "" {
				resolvedScript := resolveGithubEnv(runScript)

				if step["name"] == "Commit and push changes" {
					resolvedScript = "G2_PUBLICATION_BASE=0123456789012345678901234567890123456789\nG2_PUBLICATION_BRANCH=main\nG2_PUBLICATION_RELEASE=v1.0.0\n" + resolvedScript
				}

				// For the multi-architecture case, verify variables
				resolvedScript = strings.ReplaceAll(resolvedScript, "${{ env.test_release_name_amd64 }}", "test-${tag}-linux-amd64")
				resolvedScript = strings.ReplaceAll(resolvedScript, "${{ env.test_release_name_arm64 }}", "test-${tag}-linux-arm64")
				resolvedScript = strings.ReplaceAll(resolvedScript, "${{ env.test_binary_archived_name_amd64 }}", "test")
				resolvedScript = strings.ReplaceAll(resolvedScript, "${{ env.test_binary_archived_name_arm64 }}", "test")
				resolvedScript = strings.ReplaceAll(resolvedScript, "${{ env.test_binary_installed_name }}", "test")

				cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+resolvedScript)
				cmd.Dir = tempDir
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("Failed to execute script for step %v in job %s. Error: %v\nOutput: %s\nScript:\n%s", step["name"], jobName, err, output, resolvedScript)
				}

				// Assertions on the output or state
				if step["name"] == "Process each release" {
					ebuildPath := filepath.Join(tempDir, "app-admin", "test-bin", "test-bin-1.0.0.ebuild")
					if _, err := os.Stat(ebuildPath); os.IsNotExist(err) {
						t.Errorf("Expected ebuild %s to be created, but it was not", ebuildPath)
					}

					ebuildContent, err := os.ReadFile(ebuildPath)
					require.NoError(t, err)

					// Assert 1: Standard header
					require.Contains(t, string(ebuildContent), "# SPDX-License-Identifier:", "Ebuild missing SPDX header")

					// Assert 2: Literal ebuild variables survive
					require.Contains(t, string(ebuildContent), "${DISTDIR}", "Ebuild missing literal ${DISTDIR}")
					require.Contains(t, string(ebuildContent), "${P}", "Ebuild missing literal ${P}")
					// require.Contains(t, string(ebuildContent), "${PV}", "Ebuild missing literal ${PV}")
					require.Contains(t, string(ebuildContent), "${WORKDIR}", "Ebuild missing literal ${WORKDIR}")

					// Assert 3: Tab indentation
					require.Contains(t, string(ebuildContent), "\t\tunpack ", "Ebuild missing tab indentation for unpack")
					require.NotContains(t, string(ebuildContent), "        unpack ", "Ebuild uses space indentation for unpack")
					// Issue #171: verify the physical output, not the echoed template text.
					require.Contains(t, string(ebuildContent), "\tdosym \"/usr/bin/test\" \"test\"")
					require.NotContains(t, string(ebuildContent), "    dosym \"/usr/bin/test\" \"test\"")

					// Assert 4: No overlong lines
					// g2's IndentingWhitespaceLintRule: tabs=4 positions, limit=80
					lines := strings.Split(string(ebuildContent), "\n")
					for _, line := range lines {
						if strings.HasPrefix(line, "# Generated via") || unavoidableSRCURIWidth(line) {
							continue
						}
						pos := 0
						for _, ch := range line {
							if ch == '\t' {
								pos += 4
							} else {
								pos += 1
							}
						}
						if pos > 80 {
							t.Errorf("Ebuild line too long (%d positions > 80): %s", pos, line)
						}
					}

					// Assert 5: src_unpack paths correct
					require.Contains(t, string(ebuildContent), "unpack \"${DISTDIR}/${P}-test-v1.0.0-linux-amd64-very-long-asset-name\"", "Ebuild missing correct src_unpack path for amd64")
					require.Contains(t, string(ebuildContent), "unpack \"${DISTDIR}/${P}-test-v1.0.0-linux-arm64-very-long-asset-name\"", "Ebuild missing correct src_unpack path for arm64")

					// Assert 6: Evaluate SRC_URI
					// Extract the SRC_URI assignments
					var srcURILines []string
					for _, line := range lines {
						if strings.HasPrefix(strings.TrimSpace(line), "SRC_URI=") || strings.HasPrefix(strings.TrimSpace(line), "SRC_URI+=") {
							srcURILines = append(srcURILines, line)
						}
					}
					srcURIScript := "P=test-bin\nPV=1.0.0\n" + strings.Join(srcURILines, "\n")
					srcURIScript += "\nprintf '%s' \"$SRC_URI\""

					cmd := exec.Command("bash", "-c", srcURIScript)
					output, err := cmd.Output()
					require.NoError(t, err, "Evaluating SRC_URI failed")

					evaluatedSRC_URI := string(output)

					// Assert no newlines/tabs in evaluated value
					require.NotContains(t, evaluatedSRC_URI, "\n", "Evaluated SRC_URI contains physical newline")
					require.NotContains(t, evaluatedSRC_URI, "\t", "Evaluated SRC_URI contains physical tab")
					require.NotContains(t, evaluatedSRC_URI, "\\n", "Evaluated SRC_URI contains literal backslash+n")
					require.NotContains(t, evaluatedSRC_URI, "\\t", "Evaluated SRC_URI contains literal backslash+t")

					// Assert logical value
					expectedAmd64 := " amd64? (   https://github.com/test/test/releases/download/v1.0.0/test-v1.0.0-linux-amd64-very-long-asset-name  -> test-bin-test-v1.0.0-linux-amd64-very-long-asset-name  ) "
					expectedArm64 := "arm64? (   https://github.com/test/test/releases/download/v1.0.0/test-v1.0.0-linux-arm64-very-long-asset-name  -> test-bin-test-v1.0.0-linux-arm64-very-long-asset-name  )"
					expectedFull := expectedAmd64 + "  " + expectedArm64 + "  "
					require.Equal(t, expectedFull, evaluatedSRC_URI, "Evaluated SRC_URI does not perfectly match expected logical value")

					g2LogPath := filepath.Join(tempDir, "g2_install_log.txt")
					logData, err := os.ReadFile(g2LogPath)
					require.NoError(t, err)
					require.Equal(t, "app-admin/test-bin/test-bin-1.0.0.ebuild\n", string(logData))

				}

				// Assert output file is generated correctly
				if step["name"] == "Process each release" {
					outData, err := os.ReadFile(os.Getenv("GITHUB_OUTPUT"))
					require.NoError(t, err)
					if !strings.Contains(string(outData), "generated_tag=v1.0.0") {
						t.Errorf("Expected generated_tag=v1.0.0 to be in GITHUB_OUTPUT, got: %s", string(outData))
					}
				}
			}
		}
	}
}

func TestSmokeEndToEndExecution_WebBinary_WhichBrowser(t *testing.T) {
	tempDir, cleanup := setupHermeticEnvironment(t)
	defer cleanup()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html><body><a href="downloads/v0.2.6/which_browser-0.2.6+44-linux.deb">download</a></body></html>`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	configString := `Type Web Binary
EbuildName which-browser-bin
Category www-client
Description Test Web Binary
Homepage https://example.com
License MIT
DownloadBaseUrl ` + ts.URL + `/downloads/v${VERSION}/
VersionPipeline get(` + ts.URL + `/) | html_links | regex(which_browser-([^/]+)-linux[.]deb$) | exactly_one
DownloadPipeline get(` + ts.URL + `/) | html_links | regex(.*/downloads/v[^/]+/which_browser-[^/]+-linux[.]deb$) | exactly_one
Workaround Version Replacement => s/\+/_p/g
ProgramName which-browser
Binary amd64=>which_browser-${TAG}-linux.deb > which_browser > which-browser
`

	configs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	require.Len(t, configs, 1)

	base := &GenerateGithubWorkflowBase{InputConfig: configs[0]}
	data := &GenerateWebBinaryTemplateData{
		GenerateGithubBinaryTemplateData: &GenerateGithubBinaryTemplateData{
			GenerateGithubWorkflowBase: base,
		},
	}
	data.Programs = map[string]*Program{
		"which-browser": {
			ProgramName: "which-browser",
			Binary: map[string][]string{
				"amd64": {"which_browser-${TAG}-linux.deb", "which_browser", "which-browser"},
			},
		},
	}

	tmpl, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	var buf bytes.Buffer
	err = tmpl.ExecuteTemplate(&buf, "web-binary.tmpl", data)
	require.NoError(t, err)

	yamlOutput := buf.String()

	binDir := filepath.Join(tempDir, "bin")

	mockCommand(t, binDir, "python3", `#!/bin/bash
exec /usr/bin/python3 "$1" "${@:2}"
`)

	mockCommand(t, binDir, "g2", `#!/bin/bash
if [[ "$1" == "metadata" ]]; then
	echo "g2 metadata called"
	touch "${@: -1}"
elif [[ "$1" == "ebuild" && "$2" == "next-revision" ]]; then
	echo "${@: -1}"
elif [[ "$1" == "ebuild" && "$2" == "deduplicate" ]]; then
	echo "g2 deduplicate called"
elif [[ "$1" == "cache" && "$2" == "generate" ]]; then
	echo "g2 cache generate called"
elif [[ "$1" == "manifest" && "$2" == "upsert-from-url" ]]; then
	echo "g2 manifest called"
	echo "$@" >> "${RUNNER_TEMP}/g2_manifest_log.txt"
elif [[ "$1" == "manifest" && "$2" == "verify" ]]; then
	echo "g2 manifest verify called"
else
	echo "Unknown g2 command: $@" >&2
	exit 1
fi
`)

	workflow := make(map[string]interface{})
	err = yaml.Unmarshal([]byte(yamlOutput), &workflow)
	require.NoError(t, err)

	var processReleasesScript string
	jobs := workflow["jobs"].(map[string]interface{})
	for _, jobInterface := range jobs {
		job := jobInterface.(map[string]interface{})
		steps := job["steps"].([]interface{})
		for _, stepInterface := range steps {
			step := stepInterface.(map[string]interface{})
			if step["name"] == "Process each release" || step["name"] == "Process releases" {
				processReleasesScript = step["run"].(string)
				break
			}
		}
	}

	processReleasesScript = resolveGithubEnvForPackage(processReleasesScript, "www-client", "which-browser-bin")
	processReleasesScript = strings.ReplaceAll(processReleasesScript, "${{ env.which-browser_binary_archived_name_amd64 }}", "which_browser")
	processReleasesScript = strings.ReplaceAll(processReleasesScript, "${{ env.which-browser_binary_installed_name }}", "which-browser")

	t.Setenv("RUNNER_TEMP", tempDir)
	t.Setenv("GITHUB_ENV", filepath.Join(tempDir, "github_env"))
	t.Setenv("GITHUB_OUTPUT", filepath.Join(tempDir, "github_output"))

	err = os.WriteFile(filepath.Join(tempDir, "github_env"), []byte(""), 0644)
	require.NoError(t, err)

	cmd := exec.Command("bash", "-c", processReleasesScript)
	cmd.Dir = tempDir
	out, err := cmd.CombinedOutput()

	if err != nil {
		t.Logf("Process release script failed with output: %s\nScript:\n%s", string(out), processReleasesScript)
	}
	require.NoError(t, err, "Process release script failed: %s", string(out))

	require.Contains(t, string(out), "Content changed or new version for 0.2.6_p44")
	require.Contains(t, string(out), "g2 manifest called")

	ebuildPath := filepath.Join(tempDir, "www-client", "which-browser-bin", "which-browser-bin-0.2.6_p44.ebuild")
	ebuildContent, err := os.ReadFile(ebuildPath)
	require.NoError(t, err, "Ebuild should have been generated")

	// Evaluate SRC_URI
	var srcURILines []string
	ebuildLines := strings.Split(string(ebuildContent), "\n")
	for _, line := range ebuildLines {
		if strings.HasPrefix(strings.TrimSpace(line), "SRC_URI=") || strings.HasPrefix(strings.TrimSpace(line), "SRC_URI+=") {
			srcURILines = append(srcURILines, line)
		}
	}
	srcURIScript := "P=which-browser-bin\nPV=0.2.6_p44\n" + strings.Join(srcURILines, "\n")
	srcURIScript += "\nprintf '%s' \"$SRC_URI\""

	evalCmd := exec.Command("bash", "-c", srcURIScript)
	output, evalErr := evalCmd.Output()
	require.NoError(t, evalErr, "Evaluating SRC_URI failed")
	evaluatedSRCURI := string(output)

	expectedURI := " amd64? (   " + ts.URL + "/downloads/v0.2.6/which_browser-0.2.6+44-linux.deb  -> which-browser-bin-which_browser-0.2.6+44-linux.deb  )  "
	require.Equal(t, expectedURI, evaluatedSRCURI)

	manifestLogPath := filepath.Join(tempDir, "g2_manifest_log.txt")
	manifestLogContent, err := os.ReadFile(manifestLogPath)
	require.NoError(t, err)

	logLines := strings.Split(strings.TrimSpace(string(manifestLogContent)), "\n")
	var validLines []string
	for _, line := range logLines {
		if strings.TrimSpace(line) != "" {
			validLines = append(validLines, line)
		}
	}
	require.Equal(t, 1, len(validLines), "g2 manifest should be called exactly once")
	require.Equal(t, "manifest upsert-from-url "+ts.URL+"/downloads/v0.2.6/which_browser-0.2.6+44-linux.deb which-browser-bin-0.2.6_p44-which_browser-0.2.6+44-linux.deb ./www-client/which-browser-bin/Manifest", strings.TrimSpace(validLines[0]), "g2 manifest must receive exact resolved URL and expected distfile mapping")
}

func TestSmokeEndToEndExecution_WebBinary(t *testing.T) {
	tempDir, cleanup := setupHermeticEnvironment(t)
	defer cleanup()

	binDir := filepath.Join(tempDir, "bin")
	mockCommand(t, binDir, "python3", `#!/bin/bash
EXPECTED_CMD="get(https://example.com) | rss"
if [[ "$#" -eq 2 && "$1" == "$RUNNER_TEMP/g2-pipeline.py" && "$2" == "$EXPECTED_CMD" ]]; then
	echo "2.0.0"
else
	echo "Unknown python3 command: $@" >&2
	exit 1
fi
`)

	configString := `Type Web Binary
DownloadBaseUrl https://example.com/download/${VERSION}/
EbuildName test-bin
Category app-admin
Description Test
Homepage https://www.test.io/
License MIT License
VersionPipeline get(https://example.com) | rss
Binary amd64=>test-${VERSION}.tar.gz > test > test
Symlink test=>/usr/bin/test
`
	inputConfigs, err := ParseInputConfigReader(strings.NewReader(configString))
	require.NoError(t, err)
	ic := inputConfigs[0]

	templates, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	base := &GenerateGithubWorkflowBase{
		Version:     "1.0",
		InputConfig: ic,
		ConfigFile:  "test.config",
		Now:         time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC),
	}

	ghBase := &GenerateGithubBinaryTemplateData{GenerateGithubWorkflowBase: base}
	data := &GenerateWebBinaryTemplateData{GenerateGithubBinaryTemplateData: ghBase}

	var out bytes.Buffer
	err = templates.ExecuteTemplate(&out, "web-binary.tmpl", data)
	require.NoError(t, err)

	var workflow map[string]interface{}
	err = yaml.Unmarshal(out.Bytes(), &workflow)
	require.NoError(t, err)

	jobs := workflow["jobs"].(map[string]interface{})
	for jobName, jobInterface := range jobs {
		job := jobInterface.(map[string]interface{})
		steps := job["steps"].([]interface{})
		for _, stepInterface := range steps {
			step := stepInterface.(map[string]interface{})
			runScript, ok := step["run"].(string)
			if ok && runScript != "" {
				resolvedScript := resolveGithubEnv(runScript)

				// Make sure we have the pipeline partials available
				if step["name"] == "Commit and push changes" {
					resolvedScript = "G2_PUBLICATION_BASE=0123456789012345678901234567890123456789\nG2_PUBLICATION_BRANCH=main\nG2_PUBLICATION_RELEASE=2.0.0\n" + resolvedScript
				}
				err := os.MkdirAll(filepath.Join(tempDir, "templates", "_partials"), 0755)
				require.NoError(t, err)
				err = os.WriteFile(filepath.Join(tempDir, "templates", "_partials", "pipeline.py"), []byte("print('2.0.0')"), 0755)
				require.NoError(t, err)

				cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+resolvedScript)
				cmd.Dir = tempDir
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("Failed to execute script for step %v in job %s. Error: %v\nOutput: %s\nScript:\n%s", step["name"], jobName, err, output, resolvedScript)
				}

				if step["name"] == "Process each release" {
					ebuildPath := filepath.Join(tempDir, "app-admin", "test-bin", "test-bin-1.0.0.ebuild")
					if _, err := os.Stat(ebuildPath); os.IsNotExist(err) {
						t.Errorf("Expected ebuild %s to be created, but it was not", ebuildPath)
					}
					// Exercise the physical ebuild generated by the Web Binary workflow.
					ebuildData, err := os.ReadFile(ebuildPath)
					require.NoError(t, err)
					require.Contains(t, string(ebuildData), "\tdosym \"/usr/bin/test\" \"test\"")
					require.NotContains(t, string(ebuildData), "    dosym \"/usr/bin/test\" \"test\"")

					g2LogPath := filepath.Join(tempDir, "g2_manifest_log.txt")
					logData, err := os.ReadFile(g2LogPath)
					require.NoError(t, err, "g2 manifest log must exist")

					logLines := strings.Split(strings.TrimSpace(string(logData)), "\n")

					// Filter out empty lines to get accurate count
					var validLines []string
					for _, line := range logLines {
						if strings.TrimSpace(line) != "" {
							validLines = append(validLines, line)
						}
					}

					if len(validLines) != 1 {
						t.Errorf("Expected exactly 1 g2 manifest call, got %d. Log:\n%s", len(validLines), string(logData))
					}

					expectedCall := "manifest upsert-from-url https://example.com/download/2.0.0/test-2.0.0.tar.gz test-bin-2.0.0-test-2.0.0.tar.gz ./app-admin/test-bin/Manifest"

					found := false
					for _, line := range logLines {
						if strings.Contains(line, expectedCall) {
							found = true
							break
						}
					}

					if !found {
						t.Errorf("Expected g2 manifest upsert exact call for web binary: %q\nGot log:\n%s", expectedCall, string(logData))
					}

					outData, err := os.ReadFile(os.Getenv("GITHUB_OUTPUT"))
					require.NoError(t, err)
					if !strings.Contains(string(outData), "generated_tag=2.0.0") {
						t.Errorf("Expected generated_tag=2.0.0 to be in GITHUB_OUTPUT, got: %s", string(outData))
					}
				}
			}
		}
	}
}
