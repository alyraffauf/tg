---
name: release
description: >-
  Cut a new versioned release of tg (and tgmcp): bump the version, run the Nix
  verification gate, create an annotated semver tag, and push master and the tag
  to both Tangled and GitHub using their explicit repository URLs. Use when the
  user asks to release, cut a version, tag a release, or publish a release of tg.
---

# Release Process

Cut a new semver release `vX.Y.Z` of `tg` (and `tgmcp`) and publish `master` and the tag to both Tangled and GitHub.

## Repository URLs

Always push using the explicit URLs below so the workflow does not depend on local Git remote names (worktrees often only configure `origin`):

- **Tangled (primary):** `git@tangled.org:did:plc:g5uweck3xar3m745g43giuhr` (web: `https://tangled.org/aly.gg/tg`)
- **GitHub (mirror):** `git@github.com:alyraffauf/tg.git` (web: `https://github.com/alyraffauf/tg`)

## Steps

### 1. Sync `master` and choose the version

1. Fetch the latest `master` and tags from Tangled:

   ```bash
   git fetch git@tangled.org:did:plc:g5uweck3xar3m745g43giuhr master --tags
   ```

2. Confirm the release base is up to date with `FETCH_HEAD` and the working tree is clean (`git status -s`).
3. Inspect the current version and recent changes since the previous tag:

   ```bash
   git tag --sort=-v:refname | head -n 5
   git log <prev-tag>..HEAD --oneline
   ```

4. Determine the new semver `X.Y.Z` (tag `vX.Y.Z`, matching `^[0-9]+\.[0-9]+\.[0-9]+$`) as requested by the user (or propose the appropriate semver bump if unspecified).
5. Verify the tag does not already exist locally or on either remote:

   ```bash
   git rev-parse --verify --quiet "refs/tags/vX.Y.Z"
   git ls-remote git@tangled.org:did:plc:g5uweck3xar3m745g43giuhr "refs/tags/vX.Y.Z"
   git ls-remote git@github.com:alyraffauf/tg.git "refs/tags/vX.Y.Z"
   ```

### 2. Bump the version

Update `Version` in `cmd/internal/termui/config.go` to `X.Y.Z`:

```go
Version = "X.Y.Z"
```

Both `tg` and `tgmcp` read `termui.Version`, so this single constant versions both binaries. Keep the release commit focused on `cmd/internal/termui/config.go` (land any doc or code changes before cutting the release).

### 3. Run the verification gate

Run these checks in order and fix any failures before tagging:

```bash
nix fmt
git status -s # confirm only cmd/internal/termui/config.go is modified

sys=$(nix eval --raw --impure --expr builtins.currentSystem)
nix build --no-link \
  ".#checks.${sys}.go-lint" \
  ".#checks.${sys}.go-deadcode" \
  ".#checks.${sys}.deslop-please"

nix build --no-link . .#tgmcp
```

### 4. Commit and create the annotated tag

1. Commit the version bump:

   ```bash
   git add cmd/internal/termui/config.go
   git commit -m "release: vX.Y.Z"
   ```

2. Create an annotated tag `vX.Y.Z`. Put `vX.Y.Z` on the first line, followed by concise categorized release notes summarizing user-visible changes since the previous tag (unless the user asks for a bare tag message):

   ```bash
   git tag -a "vX.Y.Z" -m "$(cat <<'EOF'
   vX.Y.Z

   ### Highlights

   - ...
   EOF
   )"
   ```

### 5. Push `master` and the tag to both Tangled and GitHub

Push the release commit to `master` and the annotated tag to both repositories using their explicit URLs:

```bash
git push git@tangled.org:did:plc:g5uweck3xar3m745g43giuhr HEAD:refs/heads/master "refs/tags/vX.Y.Z"
git push git@github.com:alyraffauf/tg.git HEAD:refs/heads/master "refs/tags/vX.Y.Z"
```

Using `HEAD:refs/heads/master` works both on a local `master` checkout and from a worktree branch rooted at `master`.

### 6. Verify the release

1. Confirm `refs/heads/master` and `refs/tags/vX.Y.Z` match on both remotes:

   ```bash
   git ls-remote git@tangled.org:did:plc:g5uweck3xar3m745g43giuhr refs/heads/master "refs/tags/vX.Y.Z*"
   git ls-remote git@github.com:alyraffauf/tg.git refs/heads/master "refs/tags/vX.Y.Z*"
   ```

2. Check Tangled CI pipelines if needed (`tg pipeline list --limit 5`):
   - Pushing `master` triggers `.tangled/workflows/build.yml` (including Cachix) and `.tangled/workflows/test.yml`.
   - Pushing a `v*` tag triggers `.tangled/workflows/website.yml` to build and deploy the docs site.

## Note on `just release`

`justfile` includes a `just release X.Y.Z` recipe, but it requires being on local `master`, assumes `upstream` and `origin` remotes are configured, writes a bare tag message, and omits `go-lint`/`go-deadcode`. Prefer the explicit steps above when releasing from an agent session or worktree.
