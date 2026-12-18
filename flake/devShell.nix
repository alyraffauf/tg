_: {
  perSystem = {
    config,
    lib,
    pkgs,
    ...
  }: {
    devShells.default = pkgs.mkShell {
      packages =
        (with pkgs; [
          golangci-lint
          gotools
          just
          python314
          uv
        ])
        ++ [
          pkgs.go_1_27
          config.packages.tg
          config.packages.deslop-please
        ]
        ++ lib.attrValues config.treefmt.build.programs;

      shellHook = ''
        echo "👋 Welcome to the tg devShell!"
      '';
    };
  };
}
