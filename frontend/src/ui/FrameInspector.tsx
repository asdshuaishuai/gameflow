import { useEffect, useMemo, useRef, useState } from "react";
import {
  QC_THRESHOLDS,
  ZOOM_LEVELS,
  checkQC,
  frameAt,
  frameDurationMs,
  onionFrames,
  onionOpacity,
  qcVerdict,
  type AnimationEntry,
} from "./frameInspector";

export interface FrameInspectorProps {
  animations: AnimationEntry[];
  /** 把相对路径解析成可加载的 URL（桌面壳里是本地文件 URL）。 */
  resolveUrl?: (rel: string) => string;
  /** "这帧有问题" → 交给上层塞进输入框。 */
  onSendToAgent?: (frameIndex: number, note: string) => void;
}

/**
 * 帧动画查看器（docs/04 §3）：主画布 + 播放控制 + QC 条 + 胶片条。
 *
 * 性能约定：帧用 <img> 一次性渲染并由浏览器缓存，播放只切换索引——
 * 不每帧重建图片对象（旧原型每帧 new Image() 的教训）。
 */
export function FrameInspector({ animations, resolveUrl, onSendToAgent }: FrameInspectorProps) {
  const [selectedID, setSelectedID] = useState(animations[0]?.id ?? "");
  const anim = animations.find((a) => a.id === selectedID) ?? animations[0];

  const [frame, setFrame] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [onion, setOnion] = useState(false);
  const [onionN, setOnionN] = useState(1);
  const [zoom, setZoom] = useState<number>(0); // 0 = 适应
  const rafRef = useRef<number | null>(null);
  const t0Ref = useRef(0);

  const total = anim?.frames.length ?? 0;
  const url = (rel: string) => (resolveUrl ? resolveUrl(rel) : rel);

  // 切动画时重置
  useEffect(() => {
    setFrame(0);
    setPlaying(false);
  }, [selectedID]);

  // 播放循环
  useEffect(() => {
    if (!playing || !anim || total === 0) return;
    t0Ref.current = performance.now() - frame * frameDurationMs(anim.fps);

    const tick = () => {
      const elapsed = performance.now() - t0Ref.current;
      const next = frameAt(anim, elapsed);
      setFrame(next);
      if (!anim.loop && next === total - 1) {
        setPlaying(false);
        return;
      }
      rafRef.current = requestAnimationFrame(tick);
    };
    rafRef.current = requestAnimationFrame(tick);
    return () => {
      if (rafRef.current !== null) cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [playing, anim?.id]);

  const onionIdx = useMemo(
    () => (onion && anim ? onionFrames(frame, total, onionN, anim.loop) : []),
    [onion, anim, frame, total, onionN],
  );

  const qcKeys = Object.keys(QC_THRESHOLDS) as Array<keyof typeof QC_THRESHOLDS>;
  const verdict = qcVerdict(anim?.qc);

  if (!anim) {
    return (
      <section className="panel" aria-label="帧动画查看器">
        <h2>帧动画查看器</h2>
        <p className="hint">还没有动画配置。阶段 8 产出 08_动画配置表.json 后这里会显示序列帧。</p>
      </section>
    );
  }

  const current = anim.frames[frame] ?? "";
  const zoomStyle =
    zoom === 0
      ? { maxWidth: "100%", maxHeight: "48vh" }
      : { width: `${zoom * 100}%`, imageRendering: "pixelated" as const };

  return (
    <section className="panel frameinspector" aria-label="帧动画查看器">
      <header className="fi__head">
        <h2>帧动画查看器</h2>
        <select
          aria-label="选择动画"
          value={anim.id}
          onChange={(e) => setSelectedID(e.target.value)}
        >
          {animations.map((a) => (
            <option key={a.id} value={a.id}>
              {a.id}（{a.frames.length} 帧 · {a.fps}fps）
            </option>
          ))}
        </select>
        <span className="hint">
          {anim.fps} fps · {total} 帧 · {anim.loop ? "循环" : "单次"}
        </span>
      </header>

      <div className="fi__qc">
        {qcKeys.map((k) => {
          const r = checkQC(anim.qc, k);
          const spec = QC_THRESHOLDS[k];
          return (
            <span
              key={k}
              className={"pill " + (r.value === null ? "pill--muted" : r.ok ? "pill--ok" : "pill--bad")}
              title={`阈值 ${spec.op === "ge" ? "≥" : "≤"} ${spec.value}`}
            >
              {r.label} {r.value === null ? "—" : r.value}
              {r.value === null ? "" : r.ok ? " ✓" : " ✗"}
            </span>
          );
        })}
        <span className={"pill " + (verdict === "pass" ? "pill--ok" : verdict === "fail" ? "pill--bad" : "pill--muted")}>
          QC {verdict === "pass" ? "达标" : verdict === "fail" ? "未达标" : "数据缺失"}
        </span>
      </div>

      <div className="fi__stage">
        <div className="fi__canvas" aria-label="当前帧">
          {onionIdx.map((idx) => (
            <img
              key={"onion-" + idx}
              className="fi__onion"
              src={url(anim.frames[idx] ?? "")}
              alt=""
              style={{ opacity: onionOpacity(frame - idx || onionN, onionN), ...zoomStyle }}
            />
          ))}
          <img
            key={current}
            className="fi__frame"
            src={url(current)}
            alt={`第 ${frame + 1} 帧`}
            style={zoomStyle}
          />
          {anim.anchor && zoom !== 0 ? (
            <>
              <span
                className="fi__anchor"
                style={{ left: anim.anchor.x * zoom, top: anim.anchor.y * zoom }}
                title="脚部质心"
              />
              <span
                className="fi__baseline"
                style={{ top: anim.anchor.y * zoom }}
                title="基线"
              />
            </>
          ) : null}
        </div>

        <div className="fi__controls">
          <div className="fi__row">
            <button type="button" onClick={() => setPlaying((p) => !p)}>
              {playing ? "暂停" : "播放"}
            </button>
            <button type="button" onClick={() => { setPlaying(false); setFrame(0); }} disabled={frame === 0}>
              ⏮
            </button>
            <button
              type="button"
              onClick={() => { setPlaying(false); setFrame((f) => Math.max(0, f - 1)); }}
              disabled={frame === 0}
            >
              ◀
            </button>
            <button
              type="button"
              onClick={() => { setPlaying(false); setFrame((f) => Math.min(total - 1, f + 1)); }}
              disabled={frame >= total - 1}
            >
              ▶
            </button>
            <span className="hint" aria-label="当前帧号">
              {frame + 1} / {total}
            </span>
          </div>

          <div className="fi__row">
            <label>
              <input type="checkbox" checked={onion} onChange={(e) => setOnion(e.target.checked)} />
              洋葱皮
            </label>
            <label>
              前
              <input
                type="number"
                min={1}
                max={5}
                value={onionN}
                onChange={(e) => setOnionN(Math.max(1, Math.min(5, Number(e.target.value) || 1)))}
                aria-label="洋葱皮层数"
                style={{ width: 48 }}
              />
              帧
            </label>
            <label>
              缩放
              <select
                aria-label="缩放"
                value={zoom}
                onChange={(e) => setZoom(Number(e.target.value))}
              >
                {ZOOM_LEVELS.map((z) => (
                  <option key={z} value={z}>
                    {z === 0 ? "适应" : `${z * 100}%`}
                  </option>
                ))}
              </select>
            </label>
          </div>

          {onSendToAgent ? (
            <button
              type="button"
              onClick={() => onSendToAgent(frame, `第 ${frame + 1} 帧有问题：`)}
            >
              这帧有问题
            </button>
          ) : null}
        </div>
      </div>

      <ol className="fi__filmstrip" aria-label="胶片条">
        {anim.frames.map((f, i) => (
          <li key={f + i}>
            <button
              type="button"
              className={"fi__thumb" + (i === frame ? " fi__thumb--current" : "")}
              aria-current={i === frame ? "true" : undefined}
              title={`第 ${i + 1} 帧`}
              onClick={() => {
                setPlaying(false);
                setFrame(i);
              }}
            >
              <img src={url(f)} alt={`帧 ${i + 1}`} />
              <span className="fi__thumbNo">{i + 1}</span>
            </button>
          </li>
        ))}
      </ol>
    </section>
  );
}
