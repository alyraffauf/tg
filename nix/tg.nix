{
  buildGoModule,
  deslopCheck,
  lib,
  installShellFiles,
  stdenv,
  git,
  openssh,
  makeWrapper,
  mcp ? false,
}: let
  name =
    if mcp
    then "tgmcp"
    else "tg";
in
  buildGoModule {
    pname = name;
    version = "dev";
    src = ../.;
    proxyVendor = true;
    vendorHash = "sha256-eIEenoT6woXw9p5J7r5/rojvqp+AOV3CWkJy+4oiSJU=";
    subPackages = ["cmd/${name}"];

    nativeBuildInputs =
      if mcp
      then [makeWrapper]
      else [installShellFiles];
    nativeCheckInputs = [git openssh deslopCheck];
    doCheck = true;

    checkPhase = ''
      runHook preCheck
      go test ./...
      runHook postCheck
    '';

    postInstall =
      if mcp
      then ''
        wrapProgram "$out/bin/tgmcp" --prefix PATH : ${lib.makeBinPath [git openssh]}
      ''
      else
        lib.optionalString (stdenv.buildPlatform.canExecute stdenv.hostPlatform) ''
          # Man page dates stay reproducible because stdenv sets SOURCE_DATE_EPOCH,
          # which cobra/doc reads when GenManHeader.Date is unset.
          manPageDir=$(mktemp -d)
          $out/bin/tg man "$manPageDir"
          installManPage "$manPageDir"/*

          installShellCompletion --cmd tg \
            --bash <($out/bin/tg completion bash) \
            --fish <($out/bin/tg completion fish) \
            --zsh <($out/bin/tg completion zsh)
        '';

    ldflags = [
      "-s"
      "-w"
    ];

    meta = with lib; {
      description =
        if mcp
        then "MCP server for Tangled"
        else "Terminal client for Tangled";
      homepage = "https://github.com/alyraffauf/tg";
      license = licenses.gpl3Plus;
      platforms = platforms.unix;
      mainProgram = name;
    };
  }
