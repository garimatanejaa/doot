#!/usr/bin/env bash
# Writes the Homebrew formula for one version.
#   scripts/formula.sh VERSION checksums.txt BASE_URL > doot.rb
# checksums.txt is what shasum prints for the four archives; BASE_URL is where they can be downloaded.
set -euo pipefail
version="${1:?version}" sums="${2:?checksums file}" base="${3:?base url}"

entry() { # os, arch
  local file="doot-$version-$1-$2.tar.gz" sum
  sum="$(awk -v f="$file" '$2 == f || $2 == "*" f {print $1}' "$sums")"
  [[ "$sum" =~ ^[0-9a-f]{64}$ ]] || { echo "no checksum for $file" >&2; exit 1; }
  printf '      url "%s/%s"\n      sha256 "%s"\n' "$base" "$file" "$sum"
}

cat <<RUBY
# Written by scripts/formula.sh in garimatanejaa/doot for each release. Do not edit by hand.
class Doot < Formula
  desc "Ask a colleague's AI agent instead of interrupting the colleague"
  homepage "https://github.com/garimatanejaa/doot"
  version "$version"

  on_macos do
    on_arm do
$(entry darwin arm64)
    end
    on_intel do
$(entry darwin amd64)
    end
  end

  on_linux do
    on_arm do
$(entry linux arm64)
    end
    on_intel do
$(entry linux amd64)
    end
  end

  def install
    bin.install "doot"
  end

  def caveats
    <<~EOS
      To ask colleagues from cmux and Claude Code, run this inside cmux:
        doot cmux
      In any other terminal, this shows the same pane:
        doot pane
    EOS
  end

  test do
    ENV["DOOT_HOME"] = testpath/"doot"
    assert_equal "doot #{version}", shell_output("#{bin}/doot version").strip
    assert_match "Your public key:", shell_output("#{bin}/doot colleague key")
  end
end
RUBY
