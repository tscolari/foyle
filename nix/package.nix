{
  lib,
  buildGoModule,
  makeWrapper,
  installShellFiles,
  stdenv,
  git,
  version ? "0-unstable",
}:

buildGoModule {
  pname = "foyle";
  inherit version;

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ../go.mod
      ../go.sum
      ../cmd
      ../internal
    ];
  };

  vendorHash = "sha256-ObM5Xn5Bp0h4+Zvk1II2RAXR9JVE6ftoOrP6VE7B2ds=";

  # No subPackages: cmd/foyle is the only main package, and leaving it unset
  # makes the check phase run every package's tests, not just cmd/foyle's.

  ldflags = [
    "-s"
    "-w"
    "-X main.version=${version}"
  ];

  nativeBuildInputs = [
    makeWrapper
    installShellFiles
  ];

  # The archive and gitinfo tests build throwaway repos and worktrees with git.
  nativeCheckInputs = [ git ];

  # foyle asks git for the worktree's top level, main repo and branch when the
  # flags don't give them. --suffix, not --prefix: the user's own git wins;
  # this is a fallback for machines without one.
  postInstall = ''
    wrapProgram $out/bin/foyle \
      --suffix PATH : ${lib.makeBinPath [ git ]}
  ''
  + lib.optionalString (stdenv.buildPlatform.canExecute stdenv.hostPlatform) ''
    installShellCompletion --cmd foyle \
      --bash <($out/bin/foyle completion bash) \
      --zsh <($out/bin/foyle completion zsh) \
      --fish <($out/bin/foyle completion fish)
  '';

  meta = {
    description = "Archive a git worktree's agent conversations as markdown";
    homepage = "https://github.com/tscolari/foyle";
    mainProgram = "foyle";
    platforms = lib.platforms.unix;
  };
}
