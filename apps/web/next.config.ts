import type { NextConfig } from "next";

const apiTarget = process.env.COMPUTE_HUB_CORE_URL || "http://127.0.0.1:8080";

// Nobody may put the dashboard into a frame and have people click on it unseen,
// and no injected tag may load a plug-in or move the address of our scripts.
const securityHeaders = [
  { key: "Content-Security-Policy", value: "frame-ancestors 'none'; object-src 'none'; base-uri 'self'; form-action 'self'" },
  { key: "X-Frame-Options", value: "DENY" },
  { key: "X-Content-Type-Options", value: "nosniff" },
  { key: "Referrer-Policy", value: "same-origin" },
];

const nextConfig: NextConfig = {
  output: "standalone",
  poweredByHeader: false,
  async headers() {
    return [{ source: "/:path*", headers: securityHeaders }];
  },
  transpilePackages: ["@compute-hub/ui", "@compute-hub/api-client"],
  webpack(config, { isServer }) {
    // noVNC uses top-level await; every browser that can run the viewer supports async.
    if (!isServer) config.output.environment = { ...config.output.environment, asyncFunction: true };
    return config;
  },
  // Pages that moved to a device or into Automations; old links keep working.
  async redirects() {
    const device = [{ type: "query" as const, key: "device", value: "(?<id>[\\w-]+)" }];
    return [
      { source: "/files", has: device, destination: "/devices/:id#files", permanent: false },
      { source: "/sessions", has: device, destination: "/devices/:id#remote", permanent: false },
      { source: "/:page(files|sessions|network)", destination: "/devices", permanent: false },
      { source: "/workflows", destination: "/automations", permanent: false },
      { source: "/jobs", destination: "/automations#runs", permanent: false },
      { source: "/ci", destination: "/automations#ci", permanent: false },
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
