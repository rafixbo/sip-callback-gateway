/** @type {import('next').NextConfig} */
const nextConfig = {
  // Static export — Flask (panel/app.py) serves out/ at / on the server.
  // No Node server needed in production; `npm run dev` for local work.
  output: "export",
  images: { unoptimized: true },
  // Small VM: MUI prerender is slow — give static generation more time.
  staticPageGenerationTimeout: 180,
  experimental: {
    optimizePackageImports: ["@mui/material", "@mui/icons-material"],
  },
};
module.exports = nextConfig;
