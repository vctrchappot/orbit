import type { NextConfig } from "next";

const apiTarget = process.env.COMPUTE_HUB_CORE_URL || "http://127.0.0.1:8080";

const nextConfig: NextConfig = {
  output: "standalone",
  transpilePackages: ["@compute-hub/ui", "@compute-hub/api-client"],
  async rewrites() {
    return [
      {
        source: "/api/v1/:path*",
        destination: `${apiTarget}/api/v1/:path*`,
      },
      {
        source: "/healthz",
        destination: `${apiTarget}/healthz`,
      },
      {
        source: "/readyz",
        destination: `${apiTarget}/readyz`,
      },
    ];
  },
};

export default nextConfig;
