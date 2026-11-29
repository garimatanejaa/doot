/** @type {import('next').NextConfig} */
const nextConfig = {
  // A fixed set of files in out/: Doot embeds and serves them, so nothing runs Node.
  output: "export",
  images: { unoptimized: true },
  reactStrictMode: true,
  poweredByHeader: false,
};

export default nextConfig;
