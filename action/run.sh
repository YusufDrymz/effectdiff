#!/usr/bin/env bash
# The steps of the GitHub Action: install, compare, comment, finish, and
# from-run, which comments for another workflow run. Inputs arrive in the
# environment, so that nothing is ever pasted into a script.
set -euo pipefail

releases=${EFFECTDIFF_RELEASES:-https://github.com/YusufDrymz/effectdiff/releases}
temp=${RUNNER_TEMP:?RUNNER_TEMP is not set}
bin=$temp/effectdiff-bin/effectdiff

fail() {
	echo "::error::$*"
	exit 2
}

check_key() {
	[[ ${INPUT_KEY:-} =~ ^[A-Za-z0-9._-]{0,64}$ ]] ||
		fail "key: use up to 64 letters, digits, dots, dashes and underscores"
}

# event prints a value of the event that started the workflow, or nothing.
event() {
	[[ -f ${GITHUB_EVENT_PATH:-} ]] || return 0
	jq -r "$1 // empty" "$GITHUB_EVENT_PATH"
}

sha256() {
	if command -v sha256sum >/dev/null; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

install_release() {
	local tag=$1 os arch name dir want
	if [[ $tag == latest ]]; then
		tag=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$releases/latest")
		tag=${tag##*/}
	fi
	[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] ||
		fail "version: \"source\", \"latest\" or a release such as v1.2.3, got \"$tag\""
	case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) fail "there is no release for $(uname -s)" ;;
	esac
	case $(uname -m) in
	x86_64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) fail "there is no release for $(uname -m)" ;;
	esac
	name=effectdiff_${tag#v}_${os}_${arch}.tar.gz
	dir=$(mktemp -d "$temp/effectdiff-download.XXXXXX")
	curl -fsSL --retry 3 -o "$dir/$name" "$releases/download/$tag/$name" ||
		fail "cannot download $name of release $tag"
	curl -fsSL --retry 3 -o "$dir/checksums.txt" "$releases/download/$tag/checksums.txt" ||
		fail "cannot download the checksums of release $tag"
	want=$(awk -v name="$name" '$2 == name { print $1 }' "$dir/checksums.txt")
	[[ -n $want && $(sha256 "$dir/$name") == "$want" ]] || fail "the checksum of $name is wrong"
	tar -xzf "$dir/$name" -C "$temp/effectdiff-bin" effectdiff
}

install() {
	mkdir -p "$temp/effectdiff-bin"
	if [[ ${INPUT_VERSION:-source} != source ]]; then
		install_release "$INPUT_VERSION"
		return
	fi
	command -v go >/dev/null || fail "version: source needs Go, add actions/setup-go before this step"
	local root
	root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
	GOTOOLCHAIN=auto GOWORK=off CGO_ENABLED=0 go build -C "$root" -o "$bin" ./cmd/effectdiff
}

marker() {
	if [[ -n $1 ]]; then
		echo "<!-- effectdiff-report:$1 -->"
	else
		echo "<!-- effectdiff-report -->"
	fi
}

failed_comment() {
	printf '**effectdiff could not compare the two versions**\n\nThe log of the run says why.\n\n%s\n' "$(marker "$1")"
}

compare() {
	check_key
	cd "${INPUT_WORKING_DIRECTORY:-.}"
	[[ $(git rev-parse --is-shallow-repository) == false ]] ||
		fail "the checkout is shallow, effectdiff needs the history to find where the branch started: set \"fetch-depth: 0\" on actions/checkout"

	local config=${INPUT_CONFIG:-effectdiff.yaml} key=${INPUT_KEY:-} code=0
	local state out suffix args=() base=()
	state=$(dirname "$config")/.effectdiff
	suffix=${key:+-$key}
	# A link in the repository would lead the removal below somewhere else.
	[[ ! -L $state ]] || fail "$state is a symbolic link, effectdiff does not write through links"
	out=$temp/effectdiff$suffix
	rm -rf "$out"
	mkdir -p "$out/report" "$out/comment"
	# A result that was committed or left over must not pass for this run.
	rm -f "$state/last.json" "$state/report.html"

	# Split at spaces and newlines. There is no quoting.
	read -r -d '' -a args <<<"${INPUT_ARGS:-}" || true
	# A pull request may target another branch than the default one. A --base in
	# args comes later and wins.
	if [[ -n ${GITHUB_BASE_REF:-} ]] && git rev-parse --verify --quiet "origin/$GITHUB_BASE_REF" >/dev/null; then
		base=(--base "origin/$GITHUB_BASE_REF")
	fi

	# The output holds values of the service, which must not act as commands.
	local stop
	stop=effectdiff-$RANDOM$RANDOM$RANDOM
	echo "::stop-commands::$stop"
	"$bin" run --config "$config" ${base[@]+"${base[@]}"} ${args[@]+"${args[@]}"} || code=$?
	echo "::$stop::"

	if [[ $code -le 1 && -f $state/last.json ]] &&
		"$bin" report --config "$config" --format markdown --key "$key" --output "$out/report/comment.md"; then
		cp "$state/report.html" "$out/report/"
		# The requests side by side are large and the comment does not show them.
		jq 'del(.steps)' "$state/last.json" >"$out/comment/result.json"
	else
		code=2
		failed_comment "$key" >"$out/report/comment.md"
	fi
	if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
		cat "$out/report/comment.md" >>"$GITHUB_STEP_SUMMARY"
	fi

	local pr
	pr=$(event .pull_request.number)
	if [[ -n $pr ]]; then
		echo "$pr" >"$out/comment/pr-number"
	else
		rm -rf "$out/comment"
	fi
	{
		echo "directory=$out"
		echo "suffix=$suffix"
		echo "pull-request=$pr"
		echo "exit-code=$code"
	} >>"${GITHUB_OUTPUT:-/dev/null}"
}

# upsert writes the one comment of a pull request: upsert PR FILE MARKER
upsert() {
	local pr=$1 file=$2 me ids id
	# Installation tokens, the default one among them, cannot ask who they are.
	# Then any bot's comment with the marker is taken to be ours.
	me=$(gh api user --jq .login 2>/dev/null) || me=
	ids=$(ED_ME=$me ED_MARKER=$3 gh api --paginate "repos/$GITHUB_REPOSITORY/issues/$pr/comments?per_page=100" --jq '.[]
		| select((.body // "" | sub("\\s+$"; "") | endswith(env.ED_MARKER))
			and (if env.ED_ME == "" then .user.type == "Bot" else .user.login == env.ED_ME end))
		| .id') || return 1
	id=${ids%%$'\n'*}
	if [[ -n $id ]]; then
		gh api --method PATCH "repos/$GITHUB_REPOSITORY/issues/comments/$id" -F "body=@$file" >/dev/null
	else
		gh api --method POST "repos/$GITHUB_REPOSITORY/issues/$pr/comments" -F "body=@$file" >/dev/null
	fi
}

comment() {
	check_key
	[[ ${INPUT_COMMENT:-true} == true ]] || return 0
	local pr file
	pr=$(event .pull_request.number)
	file=$temp/effectdiff${INPUT_KEY:+-$INPUT_KEY}/report/comment.md
	[[ -n $pr && -f $file ]] || return 0
	if [[ $(event .pull_request.head.repo.full_name) != "$GITHUB_REPOSITORY" ]]; then
		echo "::notice::no comment: a pull request from a fork has a read-only token, see docs/ci.md of effectdiff"
		return 0
	fi
	if [[ ${GITHUB_ACTOR:-} == "dependabot[bot]" ]]; then
		echo "::notice::no comment: Dependabot has a read-only token, see docs/ci.md of effectdiff"
		return 0
	fi
	upsert "$pr" "$file" "$(marker "${INPUT_KEY:-}")" ||
		echo "::warning::cannot comment, does the job have \"pull-requests: write\"?"
}

# member prints at most one byte more than LIMIT of a file in a zip. Nothing is
# unpacked to disk, so names and links in the archive do not matter.
member() {
	unzip -p "$1" "$2" 2>/dev/null | head -c "$(($3 + 1))" || true
}

# from_artifact comments what one artifact holds: from_artifact ID KEY
# The artifact was made by the code of the pull request: nothing in it is
# trusted, run or pasted anywhere. The comment is written again here.
from_artifact() {
	local id=$1 key=$2 dir pr got sha repo branch
	dir=$(mktemp -d "$temp/effectdiff-from.XXXXXX")
	gh api "repos/$GITHUB_REPOSITORY/actions/artifacts/$id/zip" >"$dir/artifact.zip"
	pr=$(member "$dir/artifact.zip" pr-number 16)
	[[ $pr =~ ^[1-9][0-9]{0,9}$ ]] || fail "the artifact does not name a pull request"

	# The number is only believed if that pull request is what the run tested.
	sha=$(event .workflow_run.head_sha)
	repo=$(event .workflow_run.head_repository.full_name)
	branch=$(event .workflow_run.head_branch)
	[[ -n $sha && -n $repo && -n $branch ]] || fail "the event does not say what the run tested"
	# The artifact cannot choose between pull requests: one commit can be open
	# against several branches, and the run does not say which of them it compared.
	got=$(ED_SHA=$sha ED_REPO=$repo gh api --method GET "repos/$GITHUB_REPOSITORY/pulls" \
		-f state=open -f "head=${repo%%/*}:$branch" -f per_page=100 --jq '.[]
		| select(.head.sha == env.ED_SHA and .head.repo.full_name == env.ED_REPO
			and .base.repo.full_name == env.GITHUB_REPOSITORY)
		| .number')
	if [[ $got != "$pr" ]]; then
		echo "::notice::no comment: $pr is not the one open pull request at the commit this run tested"
		return 0
	fi

	mkdir "$dir/.effectdiff"
	member "$dir/artifact.zip" result.json 5242880 >"$dir/.effectdiff/last.json"
	[[ $(wc -c <"$dir/.effectdiff/last.json") -le 5242880 ]] || fail "the result is too large"
	if [[ -s $dir/.effectdiff/last.json ]]; then
		"$bin" report --config "$dir/effectdiff.yaml" --format markdown --key "$key" --output "$dir/comment.md"
	else
		failed_comment "$key" >"$dir/comment.md"
	fi
	upsert "$pr" "$dir/comment.md" "$(marker "$key")"
}

from_run() {
	local run all id size name key
	run=$(event .workflow_run.id)
	[[ $run =~ ^[0-9]+$ ]] || fail "this step belongs in a workflow that runs on workflow_run"
	all=$(gh api "repos/$GITHUB_REPOSITORY/actions/runs/$run/artifacts?per_page=100" --jq '.artifacts[]
		| select(.name | test("\\Aeffectdiff-comment(-[A-Za-z0-9._-]{1,64})?\\z"))
		| "\(.id) \(.size_in_bytes) \(.name)"' | head -n 20)
	while read -r id size name; do
		[[ -n $id ]] || continue
		[[ $size -le 1048576 ]] || fail "artifact $name is too large"
		key=${name#effectdiff-comment}
		from_artifact "$id" "${key#-}"
	done <<<"$all"
}

case ${1:-} in
install) install ;;
compare) compare ;;
comment) comment ;;
finish) exit "${EXIT_CODE:-2}" ;;
from-run) from_run ;;
*) fail "usage: run.sh install|compare|comment|finish|from-run" ;;
esac
