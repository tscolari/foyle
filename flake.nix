{
  description = "foyle — archive a worktree's agent conversations as markdown";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs }:
    let
      inherit (nixpkgs) lib;

      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];

      forAllSystems = f: lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});

      version = "0.1.0" + lib.optionalString (self ? shortRev) "-${self.shortRev}";

      foyleFor = pkgs: pkgs.callPackage ./nix/package.nix { inherit version; };
    in
    {
      overlays.default = final: _prev: {
        foyle = foyleFor final;
      };

      packages = forAllSystems (
        pkgs:
        let
          foyle = foyleFor pkgs;
        in
        {
          inherit foyle;
          default = foyle;
        }
      );

      apps = forAllSystems (
        pkgs:
        let
          foyle = foyleFor pkgs;
          app = {
            type = "app";
            program = lib.getExe foyle;
            meta = { inherit (foyle.meta) description; };
          };
        in
        {
          foyle = app;
          default = app;
        }
      );

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.gopls
            pkgs.gotools
            pkgs.git
          ];
        };
      });

      # Builds the package, which runs `go test ./...` via buildGoModule's checkPhase.
      checks = forAllSystems (pkgs: {
        build = foyleFor pkgs;
      });

      homeManagerModules.default = import ./nix/hm-module.nix self;
      nixosModules.default = import ./nix/nixos-module.nix self;

      formatter = forAllSystems (pkgs: pkgs.nixfmt-tree);
    };
}
