_: {
  perSystem = {pkgs, ...}: let
    generatedLexicons = [
      "internal/tangledlex/actordefs.go"
      "internal/tangledlex/cbor_gen.go"
      "internal/tangledlex/embedcommit.go"
      "internal/tangledlex/embedimage.go"
      "internal/tangledlex/embedvideo.go"
      "internal/tangledlex/feedcomment.go"
      "internal/tangledlex/gitoid.go"
      "internal/tangledlex/gitrefs.go"
      "internal/tangledlex/graphattestation.go"
      "internal/tangledlex/keysshKey.go"
      "internal/tangledlex/labeldefs.go"
      "internal/tangledlex/markupmarkdown.go"
      "internal/tangledlex/repoartifact.go"
      "internal/tangledlex/repodeclaration.go"
      "internal/tangledlex/repodefs.go"
      "internal/tangledlex/repomanifest.go"
      "internal/tangledlex/reviewpatch.go"
      "internal/tangledlex/snippetstring.go"
      "internal/tangledlex/trackdefs.go"
      "internal/tangledlex/trackticket.go"
    ];
  in {
    treefmt.config = {
      settings.formatter.prettier.excludes = ["mcp/uv.lock"];
      settings.formatter.goimports.options = [
        "-local"
        "github.com/alyraffauf/tg"
      ];
      settings.formatter.go-mod = {
        command = pkgs.writeShellApplication {
          name = "format-go-mod";
          runtimeInputs = [pkgs.go_1_27 pkgs.coreutils];
          text = ''
            format_tmp=$(mktemp -d)
            trap 'rm -rf "$format_tmp"' EXIT
            for file in "$@"; do
              cp "$file" "$format_tmp/go.mod"
              GOTOOLCHAIN=local go mod edit -fmt "$format_tmp/go.mod"
              if ! cmp -s "$file" "$format_tmp/go.mod"; then
                cp "$format_tmp/go.mod" "$file"
              fi
            done
          '';
        };
        includes = ["go.mod" "**/go.mod"];
      };
      settings.global.excludes = ["internal/tangledlex/cbor_gen.go"];
      programs = {
        alejandra.enable = true;
        deadnix.enable = true;
        gofumpt = {
          enable = true;
          extra = true;
          excludes = generatedLexicons;
          priority = 2;
        };
        goimports = {
          enable = true;
          excludes = generatedLexicons;
          priority = 1;
        };
        prettier.enable = true;
        ruff-format.enable = true;
        shellcheck.enable = true;
        shfmt.enable = true;
        statix.enable = true;
      };
    };
  };
}
