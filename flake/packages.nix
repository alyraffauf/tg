{inputs, ...}: {
  perSystem = {
    lib,
    pkgs,
    ...
  }: let
    go = pkgs.go_1_27;
    tg = pkgs.callPackage ../nix/tg.nix {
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
      default = tg;
    };
    checks = {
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
