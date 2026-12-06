#!/usr/bin/env bash
# Version helper. The VERSION file is the single source of truth.
#
#   scripts/version.sh show              print the current version
#   scripts/version.sh bump patch|minor|major
#   scripts/version.sh set X.Y.Z
#   scripts/version.sh notes [X.Y.Z]     print that version's CHANGELOG section
#
# bump and set rewrite VERSION and turn the "Unreleased" changelog heading into
# a dated release heading, leaving a fresh empty "Unreleased" section above it.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
vfile="$root/VERSION"
clog="$root/CHANGELOG.md"

current() { tr -d '[:space:]' <"$vfile"; }

valid() { [[ $1 =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; }

die() { echo "version.sh: $*" >&2; exit 1; }

write_version() {
	local v="$1"
	valid "$v" || die "invalid version '$v' (want X.Y.Z)"
	if grep -q "^## \[$v\]" "$clog"; then
		die "CHANGELOG.md already has a section for $v"
	fi
	grep -q '^## \[Unreleased\]' "$clog" || die "CHANGELOG.md has no '## [Unreleased]' heading"

	local tmp
	tmp="$(mktemp)"
	awk -v v="$v" -v d="$(date +%F)" '
		/^## \[Unreleased\]/ && !done { print; print ""; print "## [" v "] - " d; done = 1; next }
		{ print }
	' "$clog" >"$tmp"
	mv "$tmp" "$clog"
	echo "$v" >"$vfile"
	echo "version is now $v"
}

notes() {
	local v="${1:-$(current)}"
	awk -v h="## [$v]" '
		index($0, h) == 1 { on = 1; next }
		/^## \[/ && on    { exit }
		on                { lines[++n] = $0 }
		END {
			s = 1; while (s <= n && lines[s] ~ /^[[:space:]]*$/) s++
			e = n; while (e >= s && lines[e] ~ /^[[:space:]]*$/) e--
			for (i = s; i <= e; i++) print lines[i]
		}
	' "$clog"
}

case "${1:-}" in
show)
	current
	;;
bump)
	valid "$(current)" || die "VERSION file does not hold X.Y.Z"
	IFS=. read -r major minor patch <<<"$(current)"
	case "${2:-}" in
	major) write_version "$((major + 1)).0.0" ;;
	minor) write_version "$major.$((minor + 1)).0" ;;
	patch) write_version "$major.$minor.$((patch + 1))" ;;
	*) die "usage: bump patch|minor|major" ;;
	esac
	;;
set)
	[[ -n "${2:-}" ]] || die "usage: set X.Y.Z"
	write_version "$2"
	;;
notes)
	out="$(notes "${2:-}")"
	[[ -n "$out" ]] || die "no CHANGELOG section for ${2:-$(current)}"
	printf '%s\n' "$out"
	;;
*)
	die "usage: version.sh show | bump patch|minor|major | set X.Y.Z | notes [X.Y.Z]"
	;;
esac
