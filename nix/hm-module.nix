self:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.programs.foyle;

  settings = lib.filterAttrs (_: v: v != null) (
    {
      inherit (cfg) dest;
    }
    // cfg.extraSettings
  );

  configText = lib.concatStringsSep "\n" (lib.mapAttrsToList (k: v: "${k}=${v}") settings);
in
{
  options.programs.foyle = {
    enable = lib.mkEnableOption "foyle, an archiver of a worktree's agent conversations";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      defaultText = lib.literalExpression "foyle.packages.\${system}.default";
      description = "The foyle package to install.";
    };

    dest = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "~/Library/CloudStorage/GoogleDrive-<account>/My Drive/agent-transcripts";
      description = ''
        Directory archives are written to (`dest`). It must be absolute
        after `~` expansion; foyle refuses a relative one. Null leaves it
        unset, so `foyle archive` needs `--dest`.
      '';
    };

    extraSettings = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      example = {
        some_future_key = "value";
      };
      description = ''
        Escape hatch for config keys not yet exposed as options.
        Note that foyle rejects unknown keys with a hard error.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    home.packages = [ cfg.package ];

    # Lands at ~/.config/foyle/config, where config.DefaultPath() looks.
    # Omitted entirely when nothing is set.
    xdg.configFile."foyle/config" = lib.mkIf (settings != { }) {
      text = configText + "\n";
    };
  };
}
