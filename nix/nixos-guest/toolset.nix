# Command-line tools for this VM. Add or remove packages here, then run
# `sudo nixos-rebuild switch`.
{ pkgs, ... }:
{
  programs.neovim = {
    enable = true;
    defaultEditor = true;
    viAlias = true;
    vimAlias = true;
  };

  environment.systemPackages = with pkgs; [
    curl
    wget
    git
    ripgrep
    fd
    jq
    htop
    unzip
    gnumake
    gcc
  ];
}
