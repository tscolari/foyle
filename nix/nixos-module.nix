self:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.programs.foyle;
in
{
  options.programs.foyle = {
    enable = lib.mkEnableOption "foyle, an archiver of a worktree's agent conversations";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      defaultText = lib.literalExpression "foyle.packages.\${system}.default";
      description = "The foyle package to install system-wide.";
    };
  };

  # foyle only reads ~/.config/foyle/config, so there is no system-wide
  # config to render here. The destination belongs in the Home Manager module.
  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];
  };
}
