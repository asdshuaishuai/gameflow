import { useEffect, useMemo, useRef, useState } from "react";
import {
  TRACK_ICON,
  TRACK_LABEL,
  clipAt,
  clipDuration,
  rulerTicks,
  sample,
  type Timeline,
  type TrackKind,
} from "./director";

export interface DirectorViewProps {
  timeline: Timeline | null;
  /** 动画名 → 帧数（预演时算帧索引用）。 */
  animFrames?: Record<string, number>;
  /** 把 ref/帧路径解析成可加载 URL（预演渲染真实帧图时使用；当前用占位块）。 */
  resolveUrl?: (rel: string) => string;
  onSeek?: (t: number) => void;
}

const PX_PER_SEC = 80;
const TRACK_HEAD_W = 96;

/**
 * 导演台时间线（docs/04 §2.4）：标尺 + 轨道头 + 片段 + 播放头 + 传输条 + 预览。
 *
 * 时间单位是秒，片段有 start/end 且没有 duration 字段——
 * 这条约束在类型层面就排除了旧原型"duration 与 start/end 二义性"的缺陷。
 */
export function DirectorView({ timeline, animFrames = {}, onSeek }: DirectorViewProps) {
  const [t, setT] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [selectedClip, setSelectedClip] = useState<string | null>(null);
  const rafRef = useRef<number | null>(null);
  const t0Ref = useRef(0);

  const duration = timeline?.duration ?? 0;
  const fps = timeline?.fps ?? 12;

  useEffect(() => {
    setT(0);
    setPlaying(false);
  }, [timeline?.id]);

  // 播放：用 rAF 推进时间，到末尾停止（非循环）
  useEffect(() => {
    if (!playing || !timeline) return;
    t0Ref.current = performance.now() - t * 1000;
    const tick = () => {
      const elapsed = (performance.now() - t0Ref.current) / 1000;
      if (elapsed >= duration) {
        setT(duration);
        setPlaying(false);
        return;
      }
      setT(elapsed);
      rafRef.current = requestAnimationFrame(tick);
    };
    rafRef.current = requestAnimationFrame(tick);
    return () => {
      if (rafRef.current !== null) cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [playing, timeline?.id, duration]);

  const snap = useMemo(
    () => (timeline ? sample(timeline, t, animFrames) : null),
    [timeline, t, animFrames],
  );

  const ticks = useMemo(() => rulerTicks(duration, PX_PER_SEC), [duration]);

  const seek = (nt: number) => {
    const clamped = Math.max(0, Math.min(duration, nt));
    setT(clamped);
    onSeek?.(clamped);
  };

  if (!timeline) {
    return (
      <section className="panel" aria-label="导演台">
        <h2>导演台</h2>
        <p className="hint">
          还没有时间线。agent 可在 director/timelines/&lt;id&gt;.json 写入镜头编排。
        </p>
      </section>
    );
  }

  return (
    <section className="panel director" aria-label="导演台">
      <header className="dr__head">
        <h2>{timeline.title}</h2>
        <span className="hint">
          {timeline.fps}fps · {timeline.duration}s · {timeline.resolution.w}×{timeline.resolution.h} ·{" "}
          {timeline.tracks.length} 轨
        </span>
      </header>

      <div className="dr__transport">
        <button type="button" onClick={() => setPlaying((p) => !p)}>
          {playing ? "暂停" : "播放"}
        </button>
        <button
          type="button"
          onClick={() => {
            setPlaying(false);
            seek(0);
          }}
        >
          停止
        </button>
        <button type="button" onClick={() => { setPlaying(false); seek(t - 1 / fps); }}>
          ◀ 帧
        </button>
        <button type="button" onClick={() => { setPlaying(false); seek(t + 1 / fps); }}>
          帧 ▶
        </button>
        <span className="hint" aria-label="播放头">
          {t.toFixed(2)}s / 第 {Math.floor(t * fps)} 帧
        </span>
      </div>

      <div className="dr__body">
        <div className="dr__timeline">
          {/* 标尺 */}
          <div className="dr__ruler" style={{ marginLeft: TRACK_HEAD_W }}>
            {ticks.map((tk) => (
              <span
                key={tk}
                className="dr__tick"
                style={{ left: tk * PX_PER_SEC }}
                onClick={() => seek(tk)}
                title={`跳到 ${tk}s`}
              >
                {tk}s
              </span>
            ))}
          </div>

          {/* 轨道 */}
          {timeline.tracks.map((tr) => (
            <div key={tr.id} className="dr__track">
              <div className="dr__trackhead" style={{ width: TRACK_HEAD_W }}>
                <span aria-hidden>{TRACK_ICON[tr.kind]}</span>
                <span className="dr__trackname">{tr.id}</span>
                <span className="hint">{TRACK_LABEL[tr.kind as TrackKind]}</span>
              </div>
              <div
                className="dr__lane"
                style={{ width: duration * PX_PER_SEC }}
                onClick={(e) => {
                  const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
                  seek((e.clientX - rect.left) / PX_PER_SEC);
                }}
              >
                {tr.clips.map((c) => {
                  const active = clipAt(tr, t)?.id === c.id;
                  return (
                    <button
                      key={c.id}
                      type="button"
                      className={
                        "dr__clip" +
                        (selectedClip === c.id ? " dr__clip--selected" : "") +
                        (active ? " dr__clip--active" : "")
                      }
                      style={{ left: c.start * PX_PER_SEC, width: Math.max(2, clipDuration(c) * PX_PER_SEC) }}
                      onClick={(e) => {
                        e.stopPropagation();
                        setSelectedClip(c.id);
                        seek(c.start);
                      }}
                      title={`${c.shotId ?? c.id} · ${c.start}s–${c.end}s`}
                    >
                      <span className="dr__cliplabel">{c.shotId ?? c.id}</span>
                      {c.props?.flipH === true ? (
                        <span className="dr__flip" title="水平镜像">
                          ⇋
                        </span>
                      ) : null}
                    </button>
                  );
                })}
              </div>
            </div>
          ))}

          {/* 播放头 */}
          <div
            className="dr__playhead"
            style={{ left: TRACK_HEAD_W + t * PX_PER_SEC }}
            aria-hidden
          />
        </div>

        {/* 预览窗 */}
        <div className="dr__preview" aria-label="预演">
          <div className="dr__stage">
            <div className="dr__stageInner" style={{ aspectRatio: `${timeline.resolution.w} / ${timeline.resolution.h}` }}>
              {snap && snap.actors.length > 0 ? (
                snap.actors.map((a) => (
                  <span
                    key={a.clipId}
                    className="dr__actor"
                    style={{
                      left: `50%`,
                      top: `50%`,
                      transform: `translate(-50%, -50%) translate(${a.x / 10}px, ${a.y / 10}px)` +
                        (a.flipH ? " scaleX(-1)" : ""),
                      zIndex: a.zIndex,
                    }}
                    title={`${a.shotId ?? a.clipId} · ${a.anim ?? ""} 第 ${a.frameIdx} 帧`}
                  >
                    {a.anim ? `${a.anim}#${a.frameIdx}` : a.shotId ?? "actor"}
                  </span>
                ))
              ) : (
                <span className="hint dr__empty">此刻无角色片段</span>
              )}
            </div>
          </div>
          <ul className="dr__snapshot hint">
            <li>相机 {snap?.camera ? `zoom ${snap.camera.zoom}` : "—"}</li>
            <li>角色 {snap?.actors.length ?? 0}</li>
            <li>音频 {snap?.audio.length ?? 0}</li>
          </ul>
        </div>
      </div>
    </section>
  );
}
