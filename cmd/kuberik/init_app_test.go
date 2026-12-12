package main

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// testdataDir is absolute: runInitApp changes the working directory.
var testdataDir, _ = filepath.Abs("testdata")

var update = flag.Bool("update", false, "rewrite the golden files in testdata/")

// runInitApp runs `kuberik init app` with args, writing under dir.
func runInitApp(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	// Outside any Git repository the branch default is "main".
	return runInitAppIn(t, t.TempDir(), dir, args...)
}

// runInitAppIn is runInitApp run from the working directory cwd.
func runInitAppIn(t *testing.T, cwd, dir string, args ...string) (string, error) {
	t.Helper()
	// Reset flag state between runs: cobra keeps parsed values on globals.
	for _, name := range []string{"image", "tags", "helm", "kustomize", "git-url", "repo", "dir"} {
		_ = initAppCmd.Flags().Set(name, "")
		initAppCmd.Flags().Lookup(name).Changed = false
	}
	appFlags.envs, appFlags.oneCluster, appFlags.force = nil, false, false
	appFlags.branch, appFlags.variable, appFlags.valuesPath = "", "APP_VERSION", "image.tag"
	namespace = "default"
	rootCmd.PersistentFlags().Lookup("namespace").Changed = false

	t.Chdir(cwd)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(cwd))

	out := &bytes.Buffer{}
	rootCmd.SetOut(out)
	rootCmd.SetErr(out)
	rootCmd.SetArgs(append([]string{"init", "app"}, append(args, "--dir", dir)...))
	err := rootCmd.Execute()
	return out.String(), err
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		files[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestInitAppGolden(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string // substrings of the next-steps output
	}{
		{
			name: "kustomize",
			args: []string{"hello-world", "--image", "ghcr.io/acme/hello-world"},
			want: []string{"kubectl apply -k", "main-<short sha>-<commit unix time>", "image: ghcr.io/acme/hello-world:${APP_VERSION}"},
		},
		{
			name: "helm-semver",
			args: []string{"hello-world", "--image", "ghcr.io/acme/hello-world:1.4.0", "--helm", "./charts/hello-world"},
			want: []string{"type=semver,pattern={{version}}", "Leave image.tag out of the HelmRelease"},
		},
		{
			name: "envs",
			args: []string{"hello-world", "--image", "ghcr.io/acme/hello-world", "--env", "staging,production"},
			want: []string{"in that environment's cluster", "github-token Secret", "acme/hello-world"},
		},
		{
			name: "envs-one-cluster-waves",
			args: []string{"shop", "--image", "registry.example.com/team/shop", "--git-url", "https://github.com/acme/shop.git",
				"--env", "staging,production:eu-west-1,production:us-east-1:2", "--one-cluster", "--kustomize", "./k8s/{env}"},
			want: []string{"on the cluster"},
		},
		{
			name: "helm-envs",
			args: []string{"api", "--image", "ghcr.io/acme/platform/api", "--env", "dev,prod", "--helm", "./chart", "--tags", "semver", "-n", "team-api"},
			want: []string{"deployments to acme/platform"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "kuberik")
			out, err := runInitApp(t, dir, tc.args...)
			if err != nil {
				t.Fatalf("init app: %v\n%s", err, out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
			got := readTree(t, dir)
			golden := filepath.Join(testdataDir, "init-app", tc.name)
			if *update {
				if err := os.RemoveAll(golden); err != nil {
					t.Fatal(err)
				}
				for p, c := range got {
					full := filepath.Join(golden, p)
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			want := readTree(t, golden)
			if g, w := strings.Join(keys(got), " "), strings.Join(keys(want), " "); g != w {
				t.Fatalf("files = %s\nwant    %s", g, w)
			}
			for p, c := range want {
				if got[p] != c {
					t.Errorf("%s differs from golden (run go test -run TestInitAppGolden -update):\n--- got\n%s\n--- want\n%s", p, got[p], c)
				}
			}
		})
	}
}

func TestInitAppErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no image", []string{"hello-world"}, `"image" not set`},
		{"bad name", []string{"Hello_World", "--image", "ghcr.io/acme/hello-world"}, "DNS label"},
		{"bad tier", []string{"hello-world", "--image", "ghcr.io/acme/hello-world", "--env", "uat"}, "tier must be one of"},
		{"bad wave", []string{"hello-world", "--image", "ghcr.io/acme/hello-world", "--env", "prod:eu:0"}, "wave must be"},
		{"duplicate env", []string{"hello-world", "--image", "ghcr.io/acme/hello-world", "--env", "prod,prod"}, "listed twice"},
		{"sha tags", []string{"hello-world", "--image", "ghcr.io/acme/hello-world", "--tags", "sha"}, "carry no order"},
		{"no git url", []string{"hello-world", "--image", "docker.io/acme/hello-world"}, "--git-url is required"},
		{"no repo", []string{"hello-world", "--image", "docker.io/acme/hello-world", "--git-url", "https://gitlab.com/a/b", "--env", "prod"}, "--repo owner/repo"},
		{"helm and kustomize", []string{"hello-world", "--image", "ghcr.io/acme/hello-world", "--helm", "a", "--kustomize", "b"}, "none of the others"},
		{"one cluster without envs", []string{"hello-world", "--image", "ghcr.io/acme/hello-world", "--one-cluster"}, "--one-cluster needs --env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "kuberik")
			out, err := runInitApp(t, dir, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q\n%s", err, tc.want, out)
			}
			if _, statErr := os.Stat(dir); statErr == nil {
				t.Errorf("%s was written despite the error", dir)
			}
		})
	}
}

func TestInitAppRefusesOverwrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kuberik")
	args := []string{"hello-world", "--image", "ghcr.io/acme/hello-world"}
	if out, err := runInitApp(t, dir, args...); err != nil {
		t.Fatalf("first run: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout.yaml"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runInitApp(t, dir, args...); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("second run err = %v, want a --force hint", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "rollout.yaml")); string(b) != "mine\n" {
		t.Fatal("rollout.yaml was overwritten without --force")
	}
	if _, err := runInitApp(t, dir, append(args, "--force")...); err != nil {
		t.Fatalf("--force run: %v", err)
	}
}

func TestSplitImage(t *testing.T) {
	cases := map[string][2]string{
		"ghcr.io/acme/app":              {"ghcr.io/acme/app", ""},
		"ghcr.io/acme/app:1.2.3":        {"ghcr.io/acme/app", "1.2.3"},
		"localhost:5000/app":            {"localhost:5000/app", ""},
		"localhost:5000/app:v2.0.0":     {"localhost:5000/app", "v2.0.0"},
		"ghcr.io/acme/app@sha256:abcd":  {"ghcr.io/acme/app", ""},
		"ghcr.io/acme/app:main-ab-1@sh": {"ghcr.io/acme/app", "main-ab-1"},
	}
	for in, want := range cases {
		img, tag := splitImage(in)
		if img != want[0] || tag != want[1] {
			t.Errorf("splitImage(%q) = %q, %q; want %q, %q", in, img, tag, want[0], want[1])
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestDetectBranch(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Run("not a repository", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(t.TempDir()))
		if got := detectBranch(); got != "main" {
			t.Errorf("got %q, want main", got)
		}
	})
	t.Run("current branch without origin", func(t *testing.T) {
		repo := t.TempDir()
		git(t, repo, "init", "-b", "trunk")
		t.Chdir(repo)
		if got := detectBranch(); got != "trunk" {
			t.Errorf("got %q, want trunk", got)
		}
	})
	// origin has master as default; the clone checks out another branch.
	origin := t.TempDir()
	git(t, origin, "init", "-b", "master")
	git(t, origin, "commit", "--allow-empty", "-m", "init")
	t.Run("origin HEAD from the remote", func(t *testing.T) {
		repo := t.TempDir()
		git(t, repo, "init", "-b", "feature")
		git(t, repo, "remote", "add", "origin", origin)
		t.Chdir(repo)
		if got := detectBranch(); got != "master" {
			t.Errorf("got %q, want master", got)
		}
	})
	t.Run("origin HEAD from a clone", func(t *testing.T) {
		repo := filepath.Join(t.TempDir(), "clone")
		git(t, filepath.Dir(repo), "clone", origin, repo)
		git(t, repo, "checkout", "-b", "feature")
		t.Chdir(repo)
		if got := detectBranch(); got != "master" {
			t.Errorf("got %q, want master", got)
		}
	})
}

func TestInitAppBranch(t *testing.T) {
	origin := t.TempDir()
	git(t, origin, "init", "-b", "master")
	git(t, origin, "commit", "--allow-empty", "-m", "init")
	repo := filepath.Join(t.TempDir(), "clone")
	git(t, filepath.Dir(repo), "clone", origin, repo)

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"detected", nil, "branch: master"},
		{"explicit wins", []string{"--branch", "release"}, "branch: release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := t.TempDir()
			args := append([]string{"hello", "--image", "ghcr.io/acme/hello"}, tc.args...)
			if _, err := runInitAppIn(t, repo, out, args...); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(out, "flux.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(b), tc.want) {
				t.Errorf("flux.yaml lacks %q:\n%s", tc.want, b)
			}
		})
	}
}

// TestInitAppNextStepsLabelsEnough: the image hint says metadata-action's
// labels are enough, not that annotations are required.
func TestInitAppNextStepsLabelsEnough(t *testing.T) {
	out, err := runInitApp(t, filepath.Join(t.TempDir(), "kuberik"), "hello-world", "--image", "ghcr.io/acme/hello-world")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "labels\n     docker/metadata-action sets are enough; index annotations work too.") || strings.Contains(out, "Annotate the image index") {
		t.Errorf("next steps lack the labels hint:\n%s", out)
	}
}
