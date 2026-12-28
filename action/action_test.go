// The action is a shell script. These tests run its steps against a real git
// repository, with a fake gh and a fake effectdiff.
package action_test

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeGH answers from files in $FAKE and applies --jq with the real jq.
const fakeGH = `#!/usr/bin/env bash
method=GET path= filter= body=
shift
while [[ $# -gt 0 ]]; do
	case $1 in
	--method) method=$2; shift ;;
	--jq) filter=$2; shift ;;
	-F) body=${2#body=@}; shift ;;
	-f) echo "$2" >>"$FAKE/query"; shift ;;
	--paginate) ;;
	*) path=$1 ;;
	esac
	shift
done
echo "$method $path" >>"$FAKE/calls"
answer() { if [[ -n $filter ]]; then jq -r "$filter" "$1"; else cat "$1"; fi; }
case "$method $path" in
"GET user") echo '{"message":"Resource not accessible by integration"}'; exit 1 ;;
"GET "*/comments*) answer "$FAKE/comments.json" ;;
"GET "*/runs/*/artifacts*) answer "$FAKE/artifacts.json" ;;
"GET "*/zip) cat "$FAKE/artifact.zip" ;;
"GET "*/pulls) answer "$FAKE/pulls.json" ;;
"POST "* | "PATCH "*) [[ -z $FAKE_READONLY ]] || exit 1; cp "$body" "$FAKE/body" ;;
*) exit 1 ;;
esac
`

// fakeEffectdiff writes a result like "run" does and passes its input on.
const fakeEffectdiff = `#!/usr/bin/env bash
echo "$*" >>"$FAKE/effectdiff"
dir=.effectdiff file=
while [[ $# -gt 0 ]]; do
	case $1 in
	--config) dir=$(dirname "$2")/.effectdiff ;;
	--output) file=$2 ;;
	--key) key=$2 ;;
	run) command=run ;;
	report) command=report ;;
	esac
	shift
done
if [[ $command == run ]]; then
	echo "::add-mask::from the service"
	[[ $FAKE_CODE == 2 ]] && exit 2
	mkdir -p "$dir"
	echo '{"requests":3,"steps":[{}]}' >"$dir/last.json"
	echo page >"$dir/report.html"
	exit "${FAKE_CODE:-1}"
fi
{ cat "$dir/last.json"; echo "<!-- effectdiff-report${key:+:$key} -->"; } >"$file"
`

type job struct {
	t              *testing.T
	fake, temp, wd string
	env            map[string]string
}

func newJob(t *testing.T) *job {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the action runs on Linux and macOS")
	}
	for _, tool := range []string{"bash", "jq", "git", "unzip"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs " + tool)
		}
	}
	root := t.TempDir()
	j := &job{t: t, fake: filepath.Join(root, "fake"), temp: filepath.Join(root, "temp"), wd: filepath.Join(root, "repo")}
	j.write(filepath.Join(j.fake, "bin", "gh"), fakeGH)
	j.write(filepath.Join(j.temp, "effectdiff-bin", "effectdiff"), fakeEffectdiff)
	j.write(filepath.Join(j.fake, "comments.json"), "[]")
	j.write(filepath.Join(j.wd, "file"), "x")
	for _, args := range [][]string{{"init", "-q"}, {"add", "file"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "one"}} {
		j.git(j.wd, args...)
	}
	j.env = map[string]string{
		"FAKE": j.fake, "RUNNER_TEMP": j.temp, "GITHUB_REPOSITORY": "acme/shop",
		"GITHUB_EVENT_PATH":   filepath.Join(j.fake, "event.json"),
		"GITHUB_STEP_SUMMARY": filepath.Join(j.fake, "summary"),
		"GITHUB_OUTPUT":       filepath.Join(j.fake, "output"),
		"GITHUB_BASE_REF":     "", "GITHUB_ACTOR": "someone", "FAKE_CODE": "", "FAKE_READONLY": "",
		"INPUT_WORKING_DIRECTORY": j.wd, "INPUT_KEY": "", "INPUT_ARGS": "", "INPUT_CONFIG": "", "INPUT_VERSION": "",
		"PATH": filepath.Join(j.fake, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"),
	}
	j.pullRequest("acme/shop")
	return j
}

func (j *job) write(path, content string) {
	j.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		j.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		j.t.Fatal(err)
	}
}

func (j *job) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(j.fake, name))
	return string(data)
}

func (j *job) git(dir string, args ...string) {
	j.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		j.t.Fatalf("git %v: %s", args, out)
	}
}

func (j *job) pullRequest(head string) {
	j.write(filepath.Join(j.fake, "event.json"), `{"pull_request":{"number":7,"head":{"repo":{"full_name":"`+head+`"}}}}`)
}

func (j *job) step(name string) (string, int) {
	j.t.Helper()
	cmd := exec.Command("bash", "run.sh", name)
	cmd.Env = os.Environ()
	for k, v := range j.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		j.t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func (j *job) must(name string) string {
	j.t.Helper()
	out, code := j.step(name)
	if code != 0 {
		j.t.Fatalf("%s: exit %d\n%s", name, code, out)
	}
	return out
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q is not in %q", part, text)
		}
	}
}

func TestCompare(t *testing.T) {
	j := newJob(t)
	j.env["INPUT_ARGS"] = "--head HEAD\n-- npm test"
	j.env["INPUT_KEY"] = "api"
	out := j.must("compare")
	// Workflow commands are off while values of the service are printed.
	stop := strings.Index(out, "::stop-commands::")
	if at := strings.Index(out, "::add-mask::"); stop < 0 || at < stop || strings.LastIndex(out, "::effectdiff-") < at {
		t.Errorf("output: %s", out)
	}
	contains(t, j.read("effectdiff"), "run --config effectdiff.yaml --head HEAD -- npm test", "report --config effectdiff.yaml --format markdown --key api")
	contains(t, j.read("output"), "exit-code=1\n", "suffix=-api\n", "pull-request=7\n")
	contains(t, j.read("summary"), "<!-- effectdiff-report:api -->")
	result, err := os.ReadFile(filepath.Join(j.temp, "effectdiff-api", "comment", "result.json"))
	if err != nil || strings.Contains(string(result), "steps") {
		t.Errorf("result.json: %s %v", result, err)
	}
}

func TestFailedComparison(t *testing.T) {
	j := newJob(t)
	// A result that came with the checkout must not be reported.
	j.write(filepath.Join(j.wd, ".effectdiff", "last.json"), `{"stale":true}`)
	j.env["FAKE_CODE"] = "2"
	j.must("compare")
	j.must("comment")
	contains(t, j.read("output"), "exit-code=2\n")
	contains(t, j.read("body"), "could not compare", "<!-- effectdiff-report -->")
	j.env["EXIT_CODE"] = "2"
	if _, code := j.step("finish"); code != 2 {
		t.Errorf("finish: %d", code)
	}
}

func TestShallow(t *testing.T) {
	j := newJob(t)
	j.git(j.wd, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "two", "--allow-empty")
	clone := filepath.Join(filepath.Dir(j.wd), "clone")
	j.git(filepath.Dir(j.wd), "clone", "-q", "--depth", "1", "file://"+j.wd, clone)
	j.env["INPUT_WORKING_DIRECTORY"] = clone
	out, code := j.step("compare")
	if code != 2 || j.read("effectdiff") != "" {
		t.Errorf("exit %d", code)
	}
	contains(t, out, "::error::", "fetch-depth: 0")
}

func TestKey(t *testing.T) {
	j := newJob(t)
	j.env["INPUT_KEY"] = "../x"
	if out, code := j.step("compare"); code != 2 {
		t.Errorf("exit %d: %s", code, out)
	}
}

func TestCreateAndUpdate(t *testing.T) {
	j := newJob(t)
	j.must("compare")
	j.must("comment")
	contains(t, j.read("calls"), "POST repos/acme/shop/issues/7/comments")
	contains(t, j.read("body"), `"requests":3`)

	// Only a bot's comment that ends with exactly this marker is ours.
	j.write(filepath.Join(j.fake, "comments.json"), `[
		{"id":1,"user":{"type":"User"},"body":"x\n<!-- effectdiff-report -->"},
		{"id":2,"user":{"type":"Bot"},"body":"x\n<!-- effectdiff-report:api -->"},
		{"id":3,"user":{"type":"Bot"},"body":"<!-- effectdiff-report --> quoted"},
		{"id":4,"user":{"type":"Bot"},"body":"x\n<!-- effectdiff-report -->\r\n"}]`)
	j.must("comment")
	contains(t, j.read("calls"), "PATCH repos/acme/shop/issues/comments/4")
}

func TestNoComment(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*job)
		want  string
	}{
		{"fork", func(j *job) { j.pullRequest("someone/shop") }, "::notice::"},
		{"dependabot", func(j *job) { j.env["GITHUB_ACTOR"] = "dependabot[bot]" }, "::notice::"},
		{"off", func(j *job) { j.env["INPUT_COMMENT"] = "false" }, ""},
		{"push", func(j *job) { j.write(filepath.Join(j.fake, "event.json"), "{}") }, ""},
		// A token without the permission must not change the result of the job.
		{"read only", func(j *job) { j.env["FAKE_READONLY"] = "1" }, "::warning::"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := newJob(t)
			c.setup(j)
			j.must("compare")
			contains(t, j.must("comment"), c.want)
			if j.read("body") != "" {
				t.Error("commented")
			}
		})
	}
}

// artifact prepares what a run of a fork's pull request leaves behind.
func (j *job) artifact(size int, files map[string]string) {
	j.t.Helper()
	f, err := os.Create(filepath.Join(j.fake, "artifact.zip"))
	if err != nil {
		j.t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, content := range files {
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write([]byte(content))
		}
		if err != nil {
			j.t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		j.t.Fatal(err)
	}
	all, _ := json.Marshal(map[string]any{"artifacts": []map[string]any{
		{"id": 5, "size_in_bytes": size, "name": "effectdiff-comment-api"},
		{"id": 6, "size_in_bytes": 1, "name": "effectdiff-comment-$(id)"},
	}})
	j.write(filepath.Join(j.fake, "artifacts.json"), string(all))
	j.write(filepath.Join(j.fake, "event.json"), `{"workflow_run":{"id":11,"head_sha":"abc","head_branch":"fix","head_repository":{"full_name":"someone/shop"}}}`)
	j.write(filepath.Join(j.fake, "pulls.json"), "["+pull(7, "abc", "someone/shop")+"]")
}

func pull(number int, sha, repo string) string {
	return fmt.Sprintf(`{"number":%d,"head":{"sha":%q,"repo":{"full_name":%q}},"base":{"repo":{"full_name":"acme/shop"}}}`, number, sha, repo)
}

func TestFromRun(t *testing.T) {
	j := newJob(t)
	// comment.md of the artifact is never posted, nor anything next to it.
	j.artifact(100, map[string]string{"pr-number": "7\n", "result.json": `{"requests":3}`, "comment.md": "@everyone", "../evil": "x"})
	j.must("from-run")
	contains(t, j.read("calls"), "GET repos/acme/shop/actions/artifacts/5/zip", "POST repos/acme/shop/issues/7/comments")
	contains(t, j.read("query"), "head=someone:fix", "state=open")
	contains(t, j.read("body"), `{"requests":3}`, "<!-- effectdiff-report:api -->")
	if strings.Contains(j.read("body"), "@everyone") || strings.Contains(j.read("calls"), "artifacts/6") {
		t.Errorf("took what it should not: %s", j.read("calls"))
	}
}

func TestFromRunRefuses(t *testing.T) {
	good := map[string]string{"pr-number": "7", "result.json": "{}"}
	cases := []struct {
		name  string
		size  int
		files map[string]string
		pull  string
		code  int
	}{
		{"large artifact", 2 << 20, good, "", 2},
		{"large result", 100, map[string]string{"pr-number": "7", "result.json": strings.Repeat(" ", 6<<20)}, "", 2},
		{"not a number", 100, map[string]string{"pr-number": "7/../../x"}, "", 2},
		{"two numbers", 100, map[string]string{"pr-number": "7\n8"}, "", 2},
		{"another commit", 100, good, "[" + pull(7, "def", "someone/shop") + "]", 0},
		{"another fork", 100, good, "[" + pull(7, "abc", "other/shop") + "]", 0},
		{"another number", 100, good, "[" + pull(8, "abc", "someone/shop") + "]", 0},
		{"two targets", 100, good, "[" + pull(7, "abc", "someone/shop") + "," + pull(8, "abc", "someone/shop") + "]", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := newJob(t)
			j.artifact(c.size, c.files)
			if c.pull != "" {
				j.write(filepath.Join(j.fake, "pulls.json"), c.pull)
			}
			out, code := j.step("from-run")
			if code != c.code {
				t.Errorf("exit %d, want %d: %s", code, c.code, out)
			}
			if j.read("body") != "" {
				t.Error("commented")
			}
		})
	}
}

// The variant of docs/ci.md in which the job that runs the code cannot write:
// no comment there, and the comment action does it for every pull request.
func TestSeparateCommentWorkflow(t *testing.T) {
	j := newJob(t)
	j.env["INPUT_COMMENT"] = "false"
	j.must("compare")
	j.must("comment")
	if j.read("calls") != "" {
		t.Errorf("the job called the API: %s", j.read("calls"))
	}
	// What the upload step of the action picks up.
	directory := filepath.Join(j.temp, "effectdiff", "comment")
	contains(t, j.read("output"), "pull-request=7")
	files := map[string]string{}
	for _, name := range []string{"pr-number", "result.json"} {
		data, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(data)
	}

	j.artifact(100, files)
	j.write(filepath.Join(j.fake, "event.json"), `{"workflow_run":{"id":11,"head_sha":"abc","head_branch":"fix","head_repository":{"full_name":"acme/shop"}}}`)
	j.write(filepath.Join(j.fake, "pulls.json"), "["+pull(7, "abc", "acme/shop")+"]")
	j.must("from-run")
	contains(t, j.read("calls"), "POST repos/acme/shop/issues/7/comments")
	contains(t, j.read("body"), `"requests": 3`)
}

func TestRelease(t *testing.T) {
	j := newJob(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("needs curl")
	}
	releases := filepath.Join(j.fake, "releases")
	dir := filepath.Join(releases, "download", "v1.2.3")
	name := "effectdiff_1.2.3_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	j.write(filepath.Join(j.fake, "content", "effectdiff"), "released")
	j.write(filepath.Join(dir, "checksums.txt"), "")
	script := `tar -czf "$1/$2" -C "$3" effectdiff && cd "$1" && { command -v sha256sum >/dev/null && sha256sum "$2" || shasum -a 256 "$2"; } >checksums.txt`
	if out, err := exec.Command("bash", "-c", script, "-", dir, name, filepath.Join(j.fake, "content")).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	j.env["EFFECTDIFF_RELEASES"] = "file://" + releases
	j.env["INPUT_VERSION"] = "v1.2.3"
	j.must("install")
	installed := filepath.Join(j.temp, "effectdiff-bin", "effectdiff")
	if got, _ := os.ReadFile(installed); string(got) != "released" {
		t.Errorf("installed %q", got)
	}

	j.write(filepath.Join(dir, "checksums.txt"), strings.Repeat("0", 64)+"  "+name+"\n")
	out, code := j.step("install")
	if code != 2 {
		t.Errorf("exit %d: %s", code, out)
	}
	contains(t, out, "checksum")

	j.env["INPUT_VERSION"] = "v1/../x"
	if _, code := j.step("install"); code != 2 {
		t.Errorf("exit %d", code)
	}
}

func TestShellcheck(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck is not installed")
	}
	if out, err := exec.Command("shellcheck", "run.sh").CombinedOutput(); err != nil {
		t.Errorf("%s", out)
	}
}
