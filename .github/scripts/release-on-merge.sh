#!/usr/bin/env bash
set -Eeuo pipefail

die() {
    printf '::error::%s\n' "$*" >&2
    exit 1
}

verify_main_contains_release_commit() {
    local phase=$1
    local main_sha comparison

    main_sha=$(gh api "repos/$repository/git/ref/heads/$default_branch" --jq '.object.sha')
    comparison=$(gh api "repos/$repository/compare/$commit_sha...$main_sha")
    jq -e '(.status == "ahead" or .status == "identical") and .behind_by == 0' \
        <<<"$comparison" >/dev/null ||
        die "$phase: release commit is not reachable from main"
}

[[ -n "${GH_TOKEN:-}" ]] || die "GH_TOKEN is required"
[[ -n "${GITHUB_REPOSITORY:-}" ]] || die "GITHUB_REPOSITORY is required"
[[ -n "${GITHUB_SHA:-}" ]] || die "GITHUB_SHA is required"
[[ "${GITHUB_EVENT_NAME:-}" == "push" ]] || die "release publication requires a push event"
[[ "${GITHUB_REF_NAME:-}" == "main" ]] || die "release publication requires the main branch"

repository="$GITHUB_REPOSITORY"
commit_sha="$GITHUB_SHA"
tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT
pulls_file="$tmp_dir/pulls.json"
pull_body_file="$tmp_dir/pull-body.md"
notes_file="$tmp_dir/release-notes.md"
published_notes_file="$tmp_dir/published-notes.md"
releases_file="$tmp_dir/releases.json"
tags_file="$tmp_dir/tags.json"

[[ "$(git rev-parse HEAD)" == "$commit_sha" ]] ||
    die "checked-out commit differs from the push event"

gh api "repos/$repository/commits/$commit_sha/pulls?per_page=100" >"$pulls_file"
pull_count=$(jq 'length' "$pulls_file")
(( pull_count < 100 )) ||
    die "too many pull requests are associated with the merged commit"

if (( pull_count == 0 )); then
    echo "No pull request is associated with $commit_sha; nothing to release."
    exit 0
fi

release_candidate_count=$(jq '
    [
        .[] |
        select(
            ((.labels // []) | any(.name == "release")) or
            ((.head.ref // "") | startswith("release/")) or
            ((.title // "") | test("^chore: prepare v[0-9]+\\.[0-9]+\\.[0-9]+ release$")) or
            ((.body // "") | contains("<!-- release-automation:"))
        )
    ] | length
' "$pulls_file")

if (( release_candidate_count == 0 )); then
    echo "The merged pull request is not marked for release; nothing to release."
    exit 0
fi

default_branch=$(gh api "repos/$repository" --jq '.default_branch')
[[ "$default_branch" == "main" ]] ||
    die "repository default branch changed from main"

verify_main_contains_release_commit "release input verification"

[[ "$pull_count" -eq 1 && "$release_candidate_count" -eq 1 ]] ||
    die "the merged commit has ambiguous release pull request associations"

jq -e '.[0].state == "closed" and
       .[0].draft == false and
       .[0].merged_at != null and
       .[0].merge_commit_sha != null and
       .[0].base.ref == "main"' "$pulls_file" >/dev/null ||
    die "the release pull request is not successfully merged into main"

[[ "$(jq -r '.[0].merge_commit_sha' "$pulls_file")" == "$commit_sha" ]] ||
    die "pull request merge commit differs from the default-branch commit"
[[ "$(jq -r '.[0].head.repo.full_name // empty' "$pulls_file")" == "$repository" ]] ||
    die "release pull request must originate in $repository"
jq -e '([.[0].labels[]?.name] | index("release")) != null' "$pulls_file" >/dev/null ||
    die "release pull request is missing the release label"

head_ref=$(jq -r '.[0].head.ref' "$pulls_file")
if [[ "$head_ref" =~ ^release/(v[0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
    version="${BASH_REMATCH[1]}"
else
    die "release branch must match release/v<major>.<minor>.<patch>"
fi

expected_title="chore: prepare $version release"
[[ "$(jq -r '.[0].title' "$pulls_file")" == "$expected_title" ]] ||
    die "release pull request title must be '$expected_title'"

jq -j '.[0].body // ""' "$pulls_file" >"$pull_body_file"
expected_marker="<!-- release-automation: $version -->"
marker_count=$(grep -Ec '^<!-- release-automation: v[0-9]+\.[0-9]+\.[0-9]+ -->$' "$pull_body_file" || true)
expected_marker_count=$(grep -Fxc "$expected_marker" "$pull_body_file" || true)
[[ "$marker_count" -eq 1 && "$expected_marker_count" -eq 1 ]] ||
    die "release pull request must contain exactly '$expected_marker'"

heading=$(grep -m1 -E '^## \[v[0-9]+\.[0-9]+\.[0-9]+\] — [0-9]{4}-[0-9]{2}-[0-9]{2}$' CHANGELOG.md || true)
[[ -n "$heading" ]] || die "CHANGELOG.md has no dated Semantic Version release heading"
changelog_version=$(sed -E 's/^## \[(v[0-9]+\.[0-9]+\.[0-9]+)\].*$/\1/' <<<"$heading")
[[ "$changelog_version" == "$version" ]] ||
    die "latest changelog version differs from the release branch"

awk -v heading="$heading" '
    $0 == heading {
        found = 1
        next
    }
    found && /^## \[/ {
        exit
    }
    found {
        print
    }
' CHANGELOG.md >"$notes_file"
sed -e '1{/^[[:space:]]*$/d;}' -e '${/^[[:space:]]*$/d;}' \
    "$notes_file" >"$notes_file.trimmed"
mv "$notes_file.trimmed" "$notes_file"
grep -q '[^[:space:]]' "$notes_file" ||
    die "changelog release entry has no release notes"

compare_prefix="[$version]: https://github.com/$repository/compare/"
mapfile -t compare_lines < <(grep -F "$compare_prefix" CHANGELOG.md || true)
[[ "${#compare_lines[@]}" -eq 1 ]] ||
    die "changelog must contain one compare link for $version"
compare_line="${compare_lines[0]}"
compare_suffix="...$version"
[[ "$compare_line" == "$compare_prefix"*"$compare_suffix" ]] ||
    die "changelog compare link has the wrong target"
previous_tag="${compare_line#"$compare_prefix"}"
previous_tag="${previous_tag%"$compare_suffix"}"
[[ "$previous_tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && "$previous_tag" != "$version" ]] ||
    die "changelog compare link has an invalid previous version"

comparison=$(gh api "repos/$repository/compare/$previous_tag...$commit_sha")
[[ "$(jq -r '.status' <<<"$comparison")" == "ahead" &&
   "$(jq -r '.behind_by' <<<"$comparison")" -eq 0 &&
   "$(jq -r '.ahead_by' <<<"$comparison")" -gt 0 ]] ||
    die "previous release is not an exact ancestor of the merged commit"

gh api "repos/$repository/releases?per_page=100" >"$releases_file"
(( $(jq 'length' "$releases_file") < 100 )) ||
    die "release history exceeds the fail-closed pagination limit"
target_releases=$(jq --arg tag "$version" '[.[] | select(.tag_name == $tag)]' "$releases_file")
target_release_count=$(jq 'length' <<<"$target_releases")
[[ "$target_release_count" -le 1 ]] ||
    die "multiple GitHub releases refer to $version"

gh api "repos/$repository/git/matching-refs/tags/$version" >"$tags_file"
target_tags=$(jq --arg ref "refs/tags/$version" '[.[] | select(.ref == $ref)]' "$tags_file")
target_tag_count=$(jq 'length' <<<"$target_tags")
[[ "$target_tag_count" -le 1 ]] ||
    die "multiple refs refer to $version"
if [[ "$target_tag_count" -eq 1 ]]; then
    [[ "$(jq -r '.[0].object.type' <<<"$target_tags")" == "commit" &&
       "$(jq -r '.[0].object.sha' <<<"$target_tags")" == "$commit_sha" ]] ||
        die "$version exists with an unexpected or divergent target"
fi

latest_stable=$(jq -r '
    [.[] |
     select(.draft == false and .prerelease == false and .published_at != null)] |
    sort_by(.published_at) |
    reverse |
    .[0].tag_name // ""
' "$releases_file")

if [[ "$target_release_count" -eq 1 ]]; then
    [[ "$(jq -r '.[0].draft' <<<"$target_releases")" == "false" &&
       "$(jq -r '.[0].prerelease' <<<"$target_releases")" == "false" &&
       "$(jq -r '.[0].published_at // empty' <<<"$target_releases")" != "" &&
       "$(jq -r '.[0].name // empty' <<<"$target_releases")" == "$version" ]] ||
        die "existing $version release is not a published stable release"
    [[ "$target_tag_count" -eq 1 ]] ||
        die "published $version release has no exact version tag"
    [[ "$latest_stable" == "$version" ]] ||
        die "a newer stable release makes the $version rerun ambiguous"
    jq -j '.[0].body // ""' <<<"$target_releases" >"$published_notes_file"
    cmp -s "$notes_file" "$published_notes_file" ||
        die "existing $version release notes differ from the merged changelog"
    echo "$version already points to $commit_sha; the release is idempotent."
    exit 0
fi

[[ "$latest_stable" == "$previous_tag" ]] ||
    die "latest published release no longer matches the reviewed compare link"

verify_main_contains_release_commit "publication precondition"

if [[ "$target_tag_count" -eq 1 ]]; then
    gh release create "$version" \
        --repo "$repository" \
        --verify-tag \
        --title "$version" \
        --notes-file "$notes_file"
else
    gh release create "$version" \
        --repo "$repository" \
        --target "$commit_sha" \
        --title "$version" \
        --notes-file "$notes_file"
fi

gh api "repos/$repository/releases?per_page=100" >"$releases_file"
gh api "repos/$repository/git/matching-refs/tags/$version" >"$tags_file"
published_release=$(jq --arg tag "$version" '[.[] | select(.tag_name == $tag)]' "$releases_file")
published_tag=$(jq --arg ref "refs/tags/$version" '[.[] | select(.ref == $ref)]' "$tags_file")
[[ "$(jq 'length' <<<"$published_release")" -eq 1 &&
   "$(jq 'length' <<<"$published_tag")" -eq 1 ]] ||
    die "release publication did not produce exactly one tag and release"
[[ "$(jq -r '.[0].object.type' <<<"$published_tag")" == "commit" &&
   "$(jq -r '.[0].object.sha' <<<"$published_tag")" == "$commit_sha" ]] ||
    die "published tag points at the wrong commit"
[[ "$(jq -r '.[0].draft' <<<"$published_release")" == "false" &&
   "$(jq -r '.[0].prerelease' <<<"$published_release")" == "false" &&
   "$(jq -r '.[0].published_at // empty' <<<"$published_release")" != "" &&
   "$(jq -r '.[0].name // empty' <<<"$published_release")" == "$version" ]] ||
    die "published GitHub release is not the expected stable release"
verify_main_contains_release_commit "publication verification"

jq -j '.[0].body // ""' <<<"$published_release" >"$published_notes_file"
cmp -s "$notes_file" "$published_notes_file" ||
    die "published release notes differ from the merged changelog"

echo "Published $version from merged commit $commit_sha."
