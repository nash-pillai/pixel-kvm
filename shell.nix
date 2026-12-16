{ pkgs ? import <nixpkgs> {
    config = {
      allowUnfree = true;
      android_sdk.accept_license = true;
    };
  }
}:
let
  android = pkgs.androidenv.composeAndroidPackages {
    platformVersions = [ "35" ];
    buildToolsVersions = [ "35.0.0" ];
    includeEmulator = false;
    includeSystemImages = false;
    includeNDK = false;
  };
  sdk = "${android.androidsdk}/libexec/android-sdk";
in
pkgs.mkShell {
  packages = [
    pkgs.go
    pkgs.jdk17_headless
    pkgs.android-tools
    pkgs.zip
    android.androidsdk
  ];
  ANDROID_HOME = sdk;
  ANDROID_JAR = "${sdk}/platforms/android-35/android.jar";
  BUILD_TOOLS = "${sdk}/build-tools/35.0.0";
}
