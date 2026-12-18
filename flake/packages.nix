{inputs, ...}: {
  perSystem = {
    config,
    lib,
    pkgs,
    ...
  }: let
    go = pkgs.go_1_27;
    # Resolve the website's extended tsconfig using the same Astro archive as Bun.
    # Each package entry in bun.lock is a single JSON array with a trailing comma.
    astro = let
      lines = map lib.trim (lib.splitString "\n" (builtins.readFile ../website/bun.lock));
      entry = lib.findFirst (lib.hasPrefix ''"astro": ['') (throw "Missing Astro in website/bun.lock") lines;
      package = builtins.fromJSON (lib.removeSuffix "," (lib.removePrefix ''"astro": '' entry));
      version = lib.removePrefix "astro@" (builtins.head package);
    in
      pkgs.fetchurl {
        url = "https://registry.npmjs.org/astro/-/astro-${version}.tgz";
        hash = lib.last package;
      };
    deslop = pkgs.writeShellApplication {
      name = "lint-tg";
      runtimeInputs = [config.packages.deslop-please pkgs.coreutils pkgs.gnutar pkgs.gzip];
      text = ''
        # Each frontend discovers sources from its own project manifest.
        deslop-please --lang go
        (cd mcp && deslop-please --lang python)

        site=website
        if [[ ! -d website/node_modules/astro ]]; then
          tmp=$(mktemp -d)
          trap 'rm -rf "$tmp"' EXIT
          cp -R website "$tmp/"
          site="$tmp/website"
          chmod -R u+w "$site"
          mkdir -p "$site/node_modules/astro"
          tar -xzf ${astro} -C "$site/node_modules/astro" --strip-components=1 package/tsconfigs package/package.json
        fi
        (cd "$site" && deslop-please --lang typescript)
      '';
    };
    tg = pkgs.callPackage ../nix/tg.nix {
      deslopCheck = config.checks.deslop-please;
      buildGoModule = pkgs.buildGoModule.override {inherit go;};
    };
    workspace = inputs.uv2nix.lib.workspace.loadWorkspace {workspaceRoot = ../mcp;};
    overlay = workspace.mkPyprojectOverlay {sourcePreference = "wheel";};
    pythonSet =
      (pkgs.callPackage inputs.pyproject-nix.build.packages {
        python = pkgs.python314;
      }).overrideScope (pkgs.lib.composeManyExtensions [
        inputs.pyproject-build-systems.overlays.wheel
        overlay
      ]);
    tgmcp = pkgs.callPackage ../nix/tgmcp.nix {
      inherit tg;
      virtualenv = pythonSet.mkVirtualEnv "tgmcp-env" workspace.deps.default;
      version = (builtins.fromTOML (builtins.readFile ../mcp/pyproject.toml)).project.version;
    };
    goLintSrc = lib.fileset.toSource {
      root = ../.;
      fileset = lib.fileset.unions [
        ../.golangci.yml
        ../SKILL.md
        ../skill.go
        ../go.mod
        ../go.sum
        ../atproto
        ../cmd
        ../internal
        ../knot
        ../spindle
        ../tangled
      ];
    };
    mkGoCheck = name: tools: script:
      pkgs.runCommand "tg-${name}" {
        nativeBuildInputs = [go] ++ tools;
      } ''
        export HOME=$(mktemp -d)
        export GOCACHE="$HOME/go-build"
        export GOMODCACHE="$HOME/go-mod"
        export GOLANGCI_LINT_CACHE="$HOME/golangci-lint"
        export GOPROXY="file://${tg.goModules}"
        export GOSUMDB=off
        export GOTOOLCHAIN=local
        export CGO_ENABLED=0
        cp -r ${goLintSrc} src
        chmod -R u+w src
        cd src
        ${script}
        touch "$out"
      '';
  in {
    packages = {
      inherit tg tgmcp;
      deslop-please = pkgs.rustPlatform.buildRustPackage {
        pname = "deslop-please";
        version = (lib.importTOML "${inputs.deslop-please}/Cargo.toml").package.version;
        src = inputs.deslop-please;
        cargoLock.lockFile = "${inputs.deslop-please}/Cargo.lock";
      };
      default = tg;
    };
    pre-commit.settings.hooks.deslop-please = {
      enable = true;
      name = "deslop-please";
      entry = lib.getExe deslop;
      pass_filenames = false;
      always_run = true;
    };

    checks = {
      deslop-please = pkgs.runCommand "tg-deslop-please" {} ''
        cd ${../.}
        ${lib.getExe deslop}
        mkdir "$out"
      '';

      go-lint = mkGoCheck "go-lint" [pkgs.golangci-lint] ''
        golangci-lint run ./...
        go vet ./...
      '';
      go-deadcode = mkGoCheck "go-deadcode" [pkgs.gotools] ''
        findings=$(deadcode -test ./...)
        if [ -n "$findings" ]; then
          printf '%s\n' "$findings" >&2
          exit 1
        fi
      '';
    };
  };
}
