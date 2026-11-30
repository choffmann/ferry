{
  description = "Development environment for ferry";

  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs?ref=nixos-unstable";
  };

  outputs = inputs: let
    goVersion = 27;
    supportedSystems = ["x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin"];
    forEachSupportedSystem = f:
      inputs.nixpkgs.lib.genAttrs supportedSystems (system:
        f {
          pkgs = import inputs.nixpkgs {inherit system;};
        });
  in {
    devShells = forEachSupportedSystem ({pkgs}: {
      default = pkgs.mkShell {
        packages = with pkgs; [
          pkgs."go_1_${toString goVersion}"
          gotools
          golangci-lint

          just
          postgresql

          opentofu
          ansible
          kubectl
          kind
          kubernetes-helm

          git
          curl
          jq
        ];
      };
    });
  };
}
