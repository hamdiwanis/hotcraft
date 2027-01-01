class Hotcraft < Formula
  desc "Hot reload for C and C++: patches a running program on every save"
  homepage "https://github.com/hamdiwanis/hotcraft"
  url "https://github.com/hamdiwanis/hotcraft/releases/download/vVERSION/hcc-darwin-arm64.tar.gz"
  sha256 "SHA256-darwin-arm64"
  license "Apache-2.0"

  on_macos do
    depends_on arch: :arm64
  end

  on_linux do
    on_intel do
      url "https://github.com/hamdiwanis/hotcraft/releases/download/vVERSION/hcc-linux-amd64.tar.gz"
      sha256 "SHA256-linux-amd64"
    end
    on_arm do
      depends_on arch: :arm64

      url "https://github.com/hamdiwanis/hotcraft/releases/download/vVERSION/hcc-linux-arm64.tar.gz"
      sha256 "SHA256-linux-arm64"
    end
  end

  def install
    bin.install "hcc"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/hcc version")
  end
end
