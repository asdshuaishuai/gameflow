import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  // 桌面壳用 file:// 加载 dist/index.html，资源必须是**相对**路径。
  // 默认的 base="/" 会生成 src="/assets/..."，file:// 下会解析到文件系统根、
  // 脚本 404、React 挂不上——表现是**纯白屏且没有任何控制台错误**（实测踩到）。
  base: "./",
  build: {
    assetsDir: "assets",
    // 打开 sourcemap：Electron 里报错只给压缩后的行列号，
    // 没有 sourcemap 就得靠猜（实测浪费很久）。体积代价可接受。
    sourcemap: true,
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
  },
});
