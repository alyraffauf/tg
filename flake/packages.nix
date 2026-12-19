{inputs, ...}: {
  perSystem = {
    config,
    lib,
    pkgs,
    system,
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
    tgmcp = tg.override {mcp = true;};
    record-demo = let
      python = pkgs.python3.withPackages (ps: [ps.pillow]);
    in
      pkgs.writeShellApplication {
        name = "record-demo";
        runtimeInputs = [
          tg
          go
          pkgs.git
          pkgs.bash
          pkgs.coreutils
          pkgs.jq
          pkgs.sway-unwrapped
          pkgs.swaybg
          pkgs.ghostty
          pkgs.grim
          pkgs.wtype
          pkgs.fish
          pkgs.dbus
          pkgs.librsvg
          pkgs.pngquant
          pkgs.ffmpeg
        ];
        text = ''
          export DEMO_FONT=${pkgs.jetbrains-mono}/share/fonts/truetype
          export XDG_DATA_DIRS="${pkgs.adwaita-icon-theme}/share:${pkgs.ghostty}/share:''${XDG_DATA_DIRS:-/usr/share}"
          exec ${python}/bin/python3 -B ${../.agents/skills/record-demo}/scripts/record.py "$@"
        '';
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
    packages =
      {
        inherit tg tgmcp;
        deslop-please = pkgs.rustPlatform.buildRustPackage {
          pname = "deslop-please";
          version = (lib.importTOML "${inputs.deslop-please}/Cargo.toml").package.version;
          src = inputs.deslop-please;
          cargoLock.lockFile = "${inputs.deslop-please}/Cargo.lock";
        };
        default = tg;
      }
      // lib.optionalAttrs (lib.hasSuffix "-linux" system) {inherit record-demo;};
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
