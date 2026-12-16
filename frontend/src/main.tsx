import { Component, StrictMode, type ErrorInfo, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import "./styles.css";
// 粗壮显示字体随包内嵌：不能依赖本机是否装了 Archivo Black，
// 否则换台机器字重就退化，Neobrutalism 的核心特征会丢。
import "@fontsource/archivo-black/400.css";

/**
 * 顶层错误边界。
 *
 * 为什么必须有（第 119 轮实测）：React 19 的渲染错误**不会冒泡到
 * window.onerror**，也不会触发 console.error——整棵组件树直接卸载，
 * 界面变成**纯白屏**，而 DevTools 里只有一句压缩后的
 * "Cannot read properties of null (reading 'length')"，连哪个组件都看不出来。
 *
 * 没有边界时，一个字段为 null 就能让整个应用"看起来没启动"。
 * 有了它：界面显示可读的错误 + 组件栈，用户能复制反馈，我们能看到栈。
 */
class RootErrorBoundary extends Component<
  { children: ReactNode },
  { error: Error | null; info: ErrorInfo | null }
> {
  state: { error: Error | null; info: ErrorInfo | null } = { error: null, info: null };

  static getDerivedStateFromError(error: Error) {
    return { error, info: null };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    this.setState({ error, info });
    // 主进程会捕获这条日志（electron/main.cjs 的 console-message）。
    console.error("[ui] 渲染崩溃:", error?.message, info?.componentStack);
  }

  render() {
    const { error, info } = this.state;
    if (!error) return this.props.children;

    return (
      <div className="app" style={{ padding: 24 }}>
        <h1 style={{ marginBottom: 12 }}>界面渲染出错</h1>
        <p className="hint" style={{ marginBottom: 16 }}>
          这是前端 bug，不是你的操作问题。下面的信息可以直接复制反馈。
        </p>
        <section className="panel">
          <h2>错误</h2>
          <pre style={{ whiteSpace: "pre-wrap", fontSize: 13 }}>{error.message}</pre>
        </section>
        {info?.componentStack ? (
          <section className="panel">
            <h2>组件栈</h2>
            <pre style={{ whiteSpace: "pre-wrap", fontSize: 12, opacity: 0.85 }}>
              {info.componentStack}
            </pre>
          </section>
        ) : null}
        <button type="button" onClick={() => this.setState({ error: null, info: null })}>
          重试
        </button>
      </div>
    );
  }
}

const root = document.getElementById("root");
if (!root) {
  throw new Error("缺少 #root");
}

createRoot(root).render(
  <StrictMode>
    <RootErrorBoundary>
      <App />
    </RootErrorBoundary>
  </StrictMode>,
);
