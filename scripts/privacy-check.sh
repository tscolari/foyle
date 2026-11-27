#!/usr/bin/env bash
# Flags personal or private information in the repository: tracked file
# content plus every commit message and author/committer identity.
#
# Always flagged:
#   - email addresses other than GitHub noreply addresses
#   - UUIDs, except those starting with 00000000- under a testdata/ directory
#   - home directory paths under /Users/
#   - commits whose author or committer email is not a GitHub noreply address
#     (including addresses without a TLD and empty ones); the committer may
#     also be exactly GitHub's own address ("noreply" at github.com), as on
#     GitHub's merge commits
# Additionally, when the denylist file exists, each non-empty line of it is
# flagged as a case-insensitive fixed string. The denylist lives outside the repository:
#   ${FOYLE_PRIVACY_DENYLIST:-$HOME/.config/jaunt-dev/privacy-denylist}
#
# Prints each hit as file:line (commits as commit <sha>:line, identities as
# commit <sha>: author|committer identity not noreply) and exits non-zero
# when there is any hit. Matched text is never printed.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

email_re='[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}'
uuid_re='[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}'
home_re='/Users/[A-Za-z0-9_][A-Za-z0-9._-]*'

denylist="${FOYLE_PRIVACY_DENYLIST:-${HOME:-}/.config/jaunt-dev/privacy-denylist}"
deny=""
if [[ -f "$denylist" ]]; then
	deny_tmp="$(mktemp)"
	trap 'rm -f "$deny_tmp"' EXIT
	grep -v '^[[:space:]]*$' "$denylist" >"$deny_tmp" || true
	if [[ -s "$deny_tmp" ]]; then deny="$deny_tmp"; fi
fi

# filter reads "<location>:<line>:<match>" records and prints "<location>:<line>"
# for each match that is not allowed.
filter() {
	awk '
	{
		match_text = $0
		sub(/^[^:]*:[^:]*:/, "", match_text)
		loc = substr($0, 1, length($0) - length(match_text) - 1)
		split(loc, parts, ":")
		file = parts[1]
		m = tolower(match_text)
		if (m ~ /@users\.noreply\.github\.com$/) next
		if (m ~ /^00000000-/ && (file ~ /^testdata\// || file ~ /\/testdata\//)) next
		print loc
	}'
}

scan_files() {
	git grep -I -n -o --no-color -E -e "$email_re" -e "$uuid_re" -e "$home_re" | filter || true
	if [[ -n "$deny" ]]; then
		git grep -I -n -i --no-color -F -f "$deny" | cut -d: -f1,2 || true
	fi
}

scan_commits() {
	local sha text
	for sha in $(git rev-list --all); do
		# The committer's email is left to scan_identities, which allows
		# GitHub's own.
		text="$(git show -s --format='%an <%ae>%n%cn%n%B' "$sha")"
		{
			grep -n -o -E -e "$email_re" -e "$uuid_re" -e "$home_re" <<<"$text" |
				sed "s/^/commit ${sha:0:12}:/" | filter
			if [[ -n "$deny" ]]; then
				grep -n -i -F -f "$deny" <<<"$text" | cut -d: -f1 | sed "s/^/commit ${sha:0:12}:/"
			fi
		} || true
	done
}

# scan_identities requires every commit's author and committer email to be a
# GitHub noreply address, whatever its shape. GitHub commits its test merges
# and web merges with its own address, so the committer may also be exactly
# that one.
scan_identities() {
	# Assembled so this file does not match itself.
	local github="noreply""@""github.com"
	git log --all --format='%H%x09%ae%x09%ce' | awk -F '\t' -v github="$github" '
	function ok(e) { return tolower(e) ~ /^[^@]+@users\.noreply\.github\.com$/ }
	{
		sha = substr($1, 1, 12)
		if (!ok($2)) print "commit " sha ": author identity not noreply"
		if (!ok($3) && $3 != github) print "commit " sha ": committer identity not noreply"
	}'
}

hits="$({
	scan_files
	scan_commits
	scan_identities
} | sort -u)"

if [[ -n "$hits" ]]; then
	echo "privacy-check: private information found:" >&2
	echo "$hits"
	exit 1
fi
echo "privacy-check: clean"
