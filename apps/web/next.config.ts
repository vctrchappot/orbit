import type { NextConfig } from "next";

const apiTarget = process.env.COMPUTE_HUB_CORE_URL || "http://127.0.0.1:8080";

const nextConfig: NextConfig = {
  output: "standalone",
  transpilePackages: ["@compute-hub/ui", "@compute-hub/api-client"],
  webpack(config, { isServer }) {
    // noVNC uses top-level await; every browser that can run the viewer supports async.
    if (!isServer) config.output.environment = { ...config.output.environment, asyncFunction: true };
    return config;
  },
  // Files, sessions and network moved to each device; old links keep working.
  async redirects() {
    const device = [{ type: "query" as const, key: "device", value: "(?<id>[\\w-]+)" }];
    return [
      { source: "/files", has: device, destination: "/devices/:id#files", permanent: false },
      { source: "/sessions", has: device, destination: "/devices/:id#remote", permanent: false },
      { source: "/:page(files|sessions|network)", destination: "/devices", permanent: false },
    ];
  },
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
