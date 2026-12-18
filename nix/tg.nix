{
  buildGoModule,
  deslopCheck,
  lib,
  installShellFiles,
  stdenv,
  git,
  openssh,
}:
buildGoModule {
  pname = "tg";
  version = "dev";
  src = ../.;
  proxyVendor = true;
  vendorHash = "sha256-cZ+tNsyK/lkk35iQ5RWl7S+RqmNoBpcvx92naFe13Es=";
  subPackages = ["cmd/tg"];

  nativeBuildInputs = [installShellFiles];
  nativeCheckInputs = [git openssh deslopCheck];
  doCheck = true;

  checkPhase = ''
    runHook preCheck
    go test ./...
    runHook postCheck
  '';

  postInstall = lib.optionalString (stdenv.buildPlatform.canExecute stdenv.hostPlatform) ''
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
    description = "Terminal client for Tangled";
    homepage = "https://github.com/alyraffauf/tg";
    license = licenses.gpl3Plus;
    platforms = platforms.unix;
    mainProgram = "tg";
  };
}
