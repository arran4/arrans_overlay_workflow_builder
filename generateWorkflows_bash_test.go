package arrans_overlay_workflow_builder

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestGeneratedBashSyntax(t *testing.T) {
	tests := []struct {
		name         string
		configString string
		templateName string
	}{
		{
			name: "Github Binary Release",
			configString: `Type Github Binary Release
GithubProjectUrl https://github.com/test/test
EbuildName test-bin
Category app-admin
Description Test
Homepage https://www.test.io/
License MIT License
`,
			templateName: "github-binary.tmpl",
		},
		{
			name: "Github AppImage Release",
			configString: `Type Github AppImage Release
GithubProjectUrl https://github.com/test/test
EbuildName test-appimage
Category app-admin
Description Test
Homepage https://www.test.io/
License MIT License
`,
			templateName: "github-appimage.tmpl",
		},
		{
			name: "Web Binary",
			configString: `Type Web Binary
DownloadBaseUrl https://example.com/download/
CustomVersionSource echo 1.0.0
EbuildName test-bin
Category app-admin
Description Test
Homepage https://www.test.io/
License MIT License
`,
			templateName: "web-binary.tmpl",
		},
		{
			name: "Web AppImage",
			configString: `Type Web AppImage
DownloadPageUrl https://example.com/
DownloadMatch .*
EbuildName test-appimage
Category app-admin
Description Test
Homepage https://www.test.io/
License MIT License
`,
			templateName: "web-appimage.tmpl",
		},
		{
			name: "Github Cmake Release",
			configString: `Type Github Cmake Release
GithubProjectUrl https://github.com/test/test
EbuildName test
Category app-admin
Description Test
Homepage https://www.test.io/
License MIT License
`,
			templateName: "github-cmake.tmpl",
		},
	}

	templates, err := ParseWorkflowTemplates()
	require.NoError(t, err)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inputConfigs, err := ParseInputConfigReader(strings.NewReader(tt.configString))
			require.NoError(t, err)
			require.Len(t, inputConfigs, 1)

			ic := inputConfigs[0]
			ic.Programs = map[string]*Program{}

			base := &GenerateGithubWorkflowBase{
				Version:     "1.0",
				InputConfig: ic,
				ConfigFile:  "test.config",
				Now:         time.Now().UTC(),
			}

			var data interface{}
			switch tt.name {
			case "Github Binary Release":
				data = &GenerateGithubBinaryTemplateData{GenerateGithubWorkflowBase: base}
			case "Github AppImage Release":
				data = &GenerateGithubAppImageTemplateData{GenerateGithubWorkflowBase: base}
			case "Web Binary":
				data = &GenerateWebBinaryTemplateData{GenerateGithubBinaryTemplateData: &GenerateGithubBinaryTemplateData{GenerateGithubWorkflowBase: base}}
			case "Web AppImage":
				data = &GenerateWebAppImageTemplateData{GenerateGithubAppImageTemplateData: &GenerateGithubAppImageTemplateData{GenerateGithubWorkflowBase: base}}
			case "Github Cmake Release":
				data = &GenerateGithubCmakeTemplateData{GenerateGithubWorkflowBase: base}
			}

			var out bytes.Buffer
			err = templates.ExecuteTemplate(&out, tt.templateName, data)
			require.NoError(t, err)

			var workflow map[string]interface{}
			err = yaml.Unmarshal(out.Bytes(), &workflow)
			require.NoError(t, err)

			jobs, ok := workflow["jobs"].(map[string]interface{})
			require.True(t, ok)

			for jobName, jobInterface := range jobs {
				job, ok := jobInterface.(map[string]interface{})
				if !ok {
					continue
				}
				steps, ok := job["steps"].([]interface{})
				if !ok {
					continue
				}
				for _, stepInterface := range steps {
					step, ok := stepInterface.(map[string]interface{})
					if !ok {
						continue
					}
					runScript, ok := step["run"].(string)
					if ok && runScript != "" {
						cmd := exec.Command("bash", "-n")
						cmd.Stdin = strings.NewReader(runScript)
						out, err := cmd.CombinedOutput()
						require.NoError(t, err, "Syntax error in bash script for job '%s' step '%v':\n%s\nScript:\n%s", jobName, step["name"], string(out), runScript)
					}
				}
			}
		})
	}
}

func TestPackagePublication(t *testing.T) {
	tmpls, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	var rendered bytes.Buffer
	require.NoError(t, tmpls.ExecuteTemplate(&rendered, "commit_and_push", nil))
	script := resolveGithubEnv(rendered.String())
	const (
		recipe      = "app-admin/test-bin/test-bin-1.0.ebuild"
		replacement = "app-admin/test-bin/test-bin-2.0.ebuild"
		cache       = "metadata/md5-cache/app-admin/test-bin-1.0"
		sibling     = "metadata/md5-cache/app-admin/test-bin-1bar-1.0"
	)
	run := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	put := func(t *testing.T, dir, path, value string) {
		t.Helper()
		path = filepath.Join(dir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
		require.NoError(t, os.WriteFile(path, []byte(value), 0644))
	}
	for _, scenario := range []string{"owned deletion", "up-to-date", "pre-staged outside", "unstaged outside", "retained cache deletion", "remote independent", "remote owned", "remote cache addition", "rejected push"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			bare := filepath.Join(root, "remote.git")
			work := filepath.Join(root, "work")
			competitor := filepath.Join(root, "competitor")
			run(t, root, "init", "--bare", "--initial-branch=main", bare)
			run(t, root, "clone", bare, work)
			configure := func(dir string) {
				run(t, dir, "config", "user.name", "Publication test")
				run(t, dir, "config", "user.email", "fixture@example.invalid")
			}
			configure(work)
			put(t, work, recipe, "old recipe")
			put(t, work, cache, "old cache")
			put(t, work, sibling, "sibling cache")
			put(t, work, "outside", "original")
			run(t, work, "add", ".")
			run(t, work, "commit", "-m", "initial")
			run(t, work, "push", "origin", "HEAD:refs/heads/main")
			run(t, root, "clone", bare, competitor)
			configure(competitor)
			if scenario == "retained cache deletion" {
				require.NoError(t, os.Remove(filepath.Join(work, cache)))
			} else if scenario != "up-to-date" {
				require.NoError(t, os.Remove(filepath.Join(work, recipe)))
				require.NoError(t, os.Remove(filepath.Join(work, cache)))
				put(t, work, replacement, "new recipe")
				put(t, work, "metadata/md5-cache/app-admin/test-bin-2.0", "new cache")
			}
			switch scenario {
			case "pre-staged outside":
				put(t, work, "outside", "outside mutation")
				run(t, work, "add", "outside")
			case "unstaged outside":
				put(t, work, "outside", "outside mutation")
			case "remote independent", "remote owned", "remote cache addition":
				path := "outside"
				if scenario == "remote owned" {
					path = recipe
				} else if scenario == "remote cache addition" {
					path = "metadata/cache/app-admin/test-bin-1.0"
				}
				put(t, competitor, path, "remote mutation")
				run(t, competitor, "add", path)
				run(t, competitor, "commit", "-m", "competitor")
				run(t, competitor, "push", "origin", "HEAD:refs/heads/main")
			case "rejected push":
				hook := filepath.Join(bare, "hooks", "pre-receive")
				require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0755))
			}
			before := run(t, bare, "rev-parse", "main")
			cmd := exec.Command("bash", "-c", script)
			cmd.Dir = work
			cmd.Env = append(os.Environ(), "GENERATED_TAG=v2.0.0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
			out, err := cmd.CombinedOutput()
			switch scenario {
			case "owned deletion", "remote independent":
				require.NoError(t, err, "%s", out)
				require.Equal(t, "new recipe", run(t, bare, "show", "main:"+replacement))
				require.Equal(t, "new cache", run(t, bare, "show", "main:metadata/md5-cache/app-admin/test-bin-2.0"))
				require.NotContains(t, strings.Split(run(t, bare, "ls-tree", "-r", "--name-only", "main"), "\n"), cache)
				require.Equal(t, "sibling cache", run(t, bare, "show", "main:"+sibling))
				if scenario == "remote independent" {
					require.Equal(t, "remote mutation", run(t, bare, "show", "main:outside"))
				}
			case "up-to-date":
				require.NoError(t, err, "%s", out)
				require.Equal(t, before, run(t, bare, "rev-parse", "main"))
			default:
				require.Error(t, err, "%s", out)
				require.Equal(t, before, run(t, bare, "rev-parse", "main"))
				if scenario == "pre-staged outside" {
					require.Equal(t, "outside mutation", run(t, work, "show", ":outside"))
					require.Equal(t, "original", run(t, work, "show", "HEAD:outside"))
				}
			}
		})
	}
}
