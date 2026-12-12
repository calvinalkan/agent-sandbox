# This flake builds the `agent-sandbox` CLI, runs the repository's hermetic Go
# and Nix verification checks (`go vet`, `backpressure/*.sh`, `golangci-lint`,
# unit tests with `-race`, `nixfmt`, `statix`, `deadnix`), and provides a
# development shell pinned to the exact toolchain those checks execute.

{
  description = "agent-sandbox - CLI tool that runs commands inside a filesystem sandbox using bwrap";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-25.11";
  };

  outputs =
    { self, nixpkgs }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};
      inherit (nixpkgs) lib;

      version = "0.1.0";
      commit = self.shortRev or self.dirtyShortRev or "nix";

      goFileset = lib.fileset.unions [
        ./go.mod
        ./go.sum
        ./cmd
        ./sandbox
      ];

      goSrc = lib.fileset.toSource {
        root = ./.;
        fileset = goFileset;
      };

      lintSrc = lib.fileset.toSource {
        root = ./.;
        fileset = lib.fileset.unions [
          goFileset
          ./.golangci.yml
          ./backpressure
        ];
      };

      nixFiles = lib.fileset.toSource {
        root = ./.;
        fileset = lib.fileset.fileFilter (file: file.hasExt "nix") ./.;
      };

      # Nixpkgs installs ast-grep only as `bin/ast-grep` to avoid colliding with
      # shadow's `sg`, while `backpressure/test-helper-order.sh` invokes `sg`.
      astGrep = pkgs.symlinkJoin {
        name = "ast-grep-with-sg";
        paths = [ pkgs.ast-grep ];
        postBuild = ''
          ln -s "$out/bin/ast-grep" "$out/bin/sg"
        '';
      };

      # Production binary definition shared by `packages` and overridden at the
      # leaf by `checks` so all Go checks reuse one vendor derivation and test
      # the exact production build configuration. Kept as an unwrapped ELF binary
      # because multicall command wrapping bind-mounts os.Executable() inside bwrap.
      agentSandboxPackage = pkgs.buildGoModule {
        pname = "agent-sandbox";
        inherit version;
        src = goSrc;
        subPackages = [ "cmd/agent-sandbox" ];
        vendorHash = "sha256-EJebrUlmzwSYD6EjddHiFDd2aJ2+ikrEr6qXFrQRV1U=";

        ldflags = [
          "-s"
          "-w"
          "-X main.version=${version}"
          "-X main.commit=${commit}"
        ];

        doCheck = false;

        meta = {
          description = "CLI tool that runs commands inside a filesystem sandbox using bwrap";
          mainProgram = "agent-sandbox";
          platforms = [ system ];
        };
      };
    in
    {
      packages.${system} = {
        agent-sandbox = agentSandboxPackage;
        default = agentSandboxPackage;
      };

      checks.${system} = {
        build = agentSandboxPackage;

        # Runs hermetic unit tests that do not require nested Linux user namespaces
        # inside Nix's build sandbox; run `make test` on a host with bwrap for full E2E.
        test = agentSandboxPackage.overrideAttrs (old: {
          pname = "agent-sandbox-test";
          inherit (agentSandboxPackage) goModules;
          nativeBuildInputs = (old.nativeBuildInputs or [ ]) ++ [
            pkgs.bubblewrap
            pkgs.git
          ];
          buildPhase = ''
            runHook preBuild
            export HOME="$(mktemp -d)"
            go test -race -run '^Test_Sandbox_' ./sandbox
            go test -race -run '^Test_(LoadConfig|CreateProjectConfigPlaceholder|ExcludeProjectConfigPlaceholderFromGit|ParseCmdFlag|ValidateDevices|ResolveConfig|FindConfig|MergeConfig|ExpandPath|Run_Shows_|Run_Global_Help|Run_Version|Run_Help|Run_.*Error|Run_Fails|ParseGitArgs|IsDangerousGit|ExtractSubcommand|EffectivePresets|MountsFromConfig|BuildSandboxCommandRules|WithAgentSandboxOnPath|FilterNestedCommandRules)' ./cmd/agent-sandbox
            runHook postBuild
          '';
          installPhase = ''
            touch "$out"
          '';
        });

        vet = agentSandboxPackage.overrideAttrs {
          pname = "agent-sandbox-vet";
          inherit (agentSandboxPackage) goModules;
          buildPhase = ''
            runHook preBuild
            go vet ./...
            runHook postBuild
          '';
          installPhase = ''
            touch "$out"
          '';
        };

        lint = agentSandboxPackage.overrideAttrs (old: {
          pname = "agent-sandbox-lint";
          src = lintSrc;
          inherit (agentSandboxPackage) goModules;
          nativeBuildInputs = (old.nativeBuildInputs or [ ]) ++ [
            astGrep
            pkgs.bash
            pkgs.git
            pkgs.golangci-lint
            pkgs.jq
            pkgs.parallel
            pkgs.ripgrep
          ];
          buildPhase = ''
            runHook preBuild
            export HOME="$(mktemp -d)"
            export GOLANGCI_LINT_CACHE="$HOME/golangci-lint"

            bash ./backpressure/no-lint-suppress.sh cmd/agent-sandbox/*.go sandbox/*.go
            bash ./backpressure/test-helper-order.sh cmd/agent-sandbox/*_test.go sandbox/*_test.go
            golangci-lint run ./...

            runHook postBuild
          '';
          installPhase = ''
            touch "$out"
          '';
        });

        formatting =
          pkgs.runCommand "agent-sandbox-formatting-check"
            {
              nativeBuildInputs = [
                pkgs.findutils
                pkgs.nixfmt-rfc-style
              ];
            }
            ''
              find ${nixFiles} -type f -name '*.nix' -exec nixfmt --check {} +
              touch "$out"
            '';

        statix =
          pkgs.runCommand "agent-sandbox-statix-check"
            {
              nativeBuildInputs = [ pkgs.statix ];
            }
            ''
              statix check ${nixFiles}
              touch "$out"
            '';

        deadnix =
          pkgs.runCommand "agent-sandbox-deadnix-check"
            {
              nativeBuildInputs = [ pkgs.deadnix ];
            }
            ''
              deadnix --fail ${nixFiles}
              touch "$out"
            '';
      };

      devShells.${system}.default = pkgs.mkShell {
        packages = [
          astGrep
          pkgs.bubblewrap
          pkgs.deadnix
          pkgs.git
          pkgs.go
          pkgs.golangci-lint
          pkgs.gnumake
          pkgs.jq
          pkgs.nixfmt-rfc-style
          pkgs.parallel
          pkgs.ripgrep
          pkgs.statix
        ];
      };

      formatter.${system} = pkgs.nixfmt-rfc-style;
    };
}
