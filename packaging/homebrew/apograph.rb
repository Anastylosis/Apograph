# Template for the Homebrew formula. The release workflow renders it into
# Anastylosis/homebrew-tap as Formula/apograph.rb, filling in VERSION and the
# four __SHA256_*__ placeholders from the release's SHA256SUMS. Keep the
# placeholders in step with the workflow: it fails on a leftover one.
class Apograph < Formula
  desc "Moves the curated part of a media library to another, verifying on the way"
  homepage "https://github.com/Anastylosis/Apograph"
  # Homebrew reads apograph-v1.2.3-darwin-arm64.tar.gz as version "64".
  version "__VERSION__"
  license "GPL-3.0-only"

  on_macos do
    on_arm do
      url "https://github.com/Anastylosis/Apograph/releases/download/v__VERSION__/apograph-v__VERSION__-darwin-arm64.tar.gz"
      sha256 "__SHA256_DARWIN_ARM64__"
    end
    on_intel do
      url "https://github.com/Anastylosis/Apograph/releases/download/v__VERSION__/apograph-v__VERSION__-darwin-amd64.tar.gz"
      sha256 "__SHA256_DARWIN_AMD64__"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/Anastylosis/Apograph/releases/download/v__VERSION__/apograph-v__VERSION__-linux-arm64.tar.gz"
      sha256 "__SHA256_LINUX_ARM64__"
    end
    on_intel do
      url "https://github.com/Anastylosis/Apograph/releases/download/v__VERSION__/apograph-v__VERSION__-linux-amd64.tar.gz"
      sha256 "__SHA256_LINUX_AMD64__"
    end
  end

  def install
    bin.install "apograph"
    generate_completions_from_executable(bin/"apograph", "completion")
  end

  test do
    # Neither touches the network.
    assert_match version.to_s, shell_output("#{bin}/apograph --version")
    system bin/"apograph", "config", "init", "--config", testpath/"config.yaml"
    assert_path_exists testpath/"config.yaml"
  end
end
