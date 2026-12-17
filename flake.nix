{
  description = "Cineio - Cinemana Stremio add-on";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      systems = [
        "aarch64-darwin"
        "aarch64-linux"
        "x86_64-darwin"
        "x86_64-linux"
      ];

      forAllSystems = nixpkgs.lib.genAttrs systems;

      cineioFor = pkgs: pkgs.buildGoModule {
        pname = "cineio";
        version = "1.2.3";

        src = pkgs.lib.cleanSourceWith {
          src = ./.;
          filter = path: type: type == "regular" &&
            (baseNameOf path == "go.mod" || pkgs.lib.hasSuffix ".go" path);
        };

        vendorHash = null;

        env.CGO_ENABLED = "0";
        ldflags = [ "-s" "-w" ];

        meta = {
          description = "Cineio - Cinemana Stremio add-on";
          mainProgram = "cineio";
          platforms = systems;
        };
      };
    in
    {
      packages = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = cineioFor pkgs;
          cineio = cineioFor pkgs;
        });

      apps = forAllSystems (system: {
        default = {
          type = "app";
          program = "${self.packages.${system}.default}/bin/cineio";
          meta.description = "Cinemana Stremio add-on";
        };
      });

      devShells = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.mkShell {
            packages = [ pkgs.go ];
          };
        });
    };
}
