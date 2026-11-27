#!/usr/bin/env bash
# Tests for privacy-check.sh. Each case builds a throwaway repository with
# isolated git config, commits a fixture and checks the script's verdict.
# Fixture values are assembled at runtime so this file never matches itself.
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/privacy-check.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export FOYLE_PRIVACY_DENYLIST="$tmp/no-denylist"

at='@'
noreply="1+someone${at}users.noreply.github.com"
email="someone${at}example.com"
home_path="/Use""rs/someone/src"
uuid="$(printf '%s-%s-%s-%s-%s' 12345678 1234 4234 8234 123456789abc)"
zero_uuid="$(printf '%s-%s-%s-%s-%s' 00000000 0000 4000 8000 000000000001)"

failures=0

# new_repo creates an empty repository and prints its path.
new_repo() {
	local dir
	dir="$(mktemp -d "$tmp/repo.XXXXXX")"
	git init -q "$dir"
	git -C "$dir" config user.name "Some One"
	git -C "$dir" config user.email "$noreply"
	echo "$dir"
}

# commit_file <repo> <path> <content> [message]
commit_file() {
	mkdir -p "$(dirname "$1/$2")"
	printf '%s\n' "$3" >"$1/$2"
	git -C "$1" add "$2"
	git -C "$1" commit -q -m "${4:-add $2}"
}

# expect <name> <pass|fail> <repo> [expected output]
expect() {
	local name="$1" want="$2" repo="$3" out status=0
	out="$(cd "$repo" && bash "$script" 2>/dev/null)" || status=$?
	if [[ "$want" == pass && $status -ne 0 ]]; then
		echo "FAIL $name: want pass, got exit $status: $out"
		failures=$((failures + 1))
	elif [[ "$want" == fail && $status -eq 0 ]]; then
		echo "FAIL $name: want fail, got pass"
		failures=$((failures + 1))
	elif [[ $# -ge 4 && "$out" != "$4" ]]; then
		echo "FAIL $name: want output '$4', got '$out'"
		failures=$((failures + 1))
	else
		echo "ok   $name"
	fi
}

r="$(new_repo)"
commit_file "$r" README.md "$(printf 'hello\ncontact: %s\n' "$noreply")"
expect "clean repo passes" pass "$r"

r="$(new_repo)"
commit_file "$r" docs/a.md "$(printf 'one\nmail %s\n' "$email")"
expect "email in file" fail "$r" "docs/a.md:2"

r="$(new_repo)"
commit_file "$r" main.go "$(printf 'package main\n\n// see %s\n' "$home_path")"
expect "home path in file" fail "$r" "main.go:3"

r="$(new_repo)"
commit_file "$r" x.txt "id $uuid"
expect "uuid in file" fail "$r" "x.txt:1"

r="$(new_repo)"
commit_file "$r" pkg/testdata/session.json "{\"uuid\": \"$zero_uuid\"}"
expect "zero uuid under testdata passes" pass "$r"

r="$(new_repo)"
commit_file "$r" pkg/session.json "{\"uuid\": \"$zero_uuid\"}"
expect "zero uuid outside testdata" fail "$r" "pkg/session.json:1"

r="$(new_repo)"
commit_file "$r" a.txt "fine" "$(printf 'subject\n\nreported by %s\n' "$email")"
expect "email in commit message" fail "$r" "commit $(git -C "$r" rev-parse --short=12 HEAD):5"

r="$(new_repo)"
git -C "$r" config user.email "$email"
commit_file "$r" a.txt "fine"
expect "non-noreply committer" fail "$r"

r="$(new_repo)"
commit_file "$r" a.txt "$(printf 'x\nthe secretword here\n')"
printf '\nsecretword\n\n' >"$tmp/denylist"
FOYLE_PRIVACY_DENYLIST="$tmp/denylist" expect "denylist entry" fail "$r" "a.txt:2"
expect "denylist absent passes" pass "$r"

short_head() { git -C "$1" rev-parse --short=12 HEAD; }

r="$(new_repo)"
printf 'fine\n' >"$r/a.txt"
git -C "$r" add a.txt
GIT_AUTHOR_NAME=T GIT_AUTHOR_EMAIL="t${at}x" git -C "$r" commit -q -m "add a.txt"
expect "author without TLD" fail "$r" "commit $(short_head "$r"): author identity not noreply"

r="$(new_repo)"
printf 'fine\n' >"$r/a.txt"
git -C "$r" add a.txt
GIT_COMMITTER_NAME=T GIT_COMMITTER_EMAIL="t${at}x" git -C "$r" commit -q -m "add a.txt"
expect "committer alone not noreply" fail "$r" "commit $(short_head "$r"): committer identity not noreply"

r="$(new_repo)"
commit_file "$r" a.txt "one"
commit_file "$r" b.txt "two"
git -C "$r" checkout -q -b side
commit_file "$r" c.txt "three"
expect "all-noreply repo with branches passes" pass "$r"

r="$(new_repo)"
commit_file "$r" a.txt "$(printf 'x\nnote: the SecretWord: here\n')"
FOYLE_PRIVACY_DENYLIST="$tmp/denylist" expect "denylist is case-insensitive in files" fail "$r" "a.txt:2"

r="$(new_repo)"
commit_file "$r" a.txt "fine" "$(printf 'subject\n\nThanks SECRETWORD\n')"
FOYLE_PRIVACY_DENYLIST="$tmp/denylist" expect "denylist is case-insensitive in commits" fail "$r" \
	"commit $(git -C "$r" rev-parse --short=12 HEAD):5"

r="$(new_repo)"
commit_file "$r" conf/a.yaml "$(printf 'one\nkey: value: mail: %s: end\n' "$email")"
expect "hit on a line with extra colons" fail "$r" "conf/a.yaml:2"

github_bot="noreply${at}github.com"

r="$(new_repo)"
printf 'fine\n' >"$r/a.txt"
git -C "$r" add a.txt
GIT_COMMITTER_NAME=GitHub GIT_COMMITTER_EMAIL="$github_bot" git -C "$r" commit -q -m "Merge pull request"
expect "GitHub as committer passes" pass "$r"

r="$(new_repo)"
printf 'fine\n' >"$r/a.txt"
git -C "$r" add a.txt
GIT_AUTHOR_NAME=GitHub GIT_AUTHOR_EMAIL="$github_bot" git -C "$r" commit -q -m "add a.txt"
expect "GitHub as author fails" fail "$r"

r="$(new_repo)"
printf 'fine\n' >"$r/a.txt"
git -C "$r" add a.txt
GIT_COMMITTER_NAME=GitHub GIT_COMMITTER_EMAIL="x$github_bot" git -C "$r" commit -q -m "add a.txt"
expect "near-GitHub committer fails" fail "$r"

if [[ $failures -gt 0 ]]; then
	echo "$failures privacy-check test(s) failed"
	exit 1
fi
