import React from "react";
import {
  AbsoluteFill,
  Easing,
  Img,
  OffthreadVideo,
  Sequence,
  interpolate,
  staticFile,
  useCurrentFrame,
} from "remotion";
import { loadFont as loadMono } from "@remotion/google-fonts/JetBrainsMono";
import { loadFont as loadInter } from "@remotion/google-fonts/Inter";
import TL from "./timeline.json";

const { fontFamily: MONO } = loadMono("normal", {
  weights: ["400", "500", "700", "800"],
  subsets: ["latin"],
});
const { fontFamily: SANS } = loadInter("normal", {
  weights: ["400", "500", "600"],
  subsets: ["latin"],
});

// Palette = the app's own tokens (app/web): black, lime accent, red for chaos.
const ACC = "#b4ff00";
const RED = "#ff2143";
const TEXT = "#d9dde0";
const DIM = "#8d949a";
const FPS = TL.fps;

const OUT = Easing.bezier(0.16, 1, 0.3, 1);
const IO = Easing.bezier(0.65, 0, 0.35, 1);
const IN = Easing.bezier(0.7, 0, 0.84, 0);

/** Clamped interpolation over seconds. */
const kf = (t: number, xs: number[], ys: number[], easing = OUT) =>
  interpolate(t, xs, ys, {
    easing,
    extrapolateLeft: "clamp",
    extrapolateRight: "clamp",
  });
const fmt = (n: number) => Math.round(n).toLocaleString("en-US");
const hash = (n: number) => {
  const x = Math.sin(n * 127.1 + 311.7) * 43758.5453;
  return x - Math.floor(x);
};

// ---------- small building blocks ----------------------------------------

/** Letters resolve from blur, ~1 char per frame. */
const CharBlur: React.FC<{
  text: string;
  t: number;
  at: number;
  color?: string;
  per?: number;
  style?: React.CSSProperties;
}> = ({ text, t, at, color, per = 0.028, style }) => (
  <span style={{ whiteSpace: "pre", color, ...style }}>
    {[...text].map((c, i) => {
      const k = kf(t, [at + i * per, at + i * per + 0.4], [0, 1]);
      return (
        <span
          key={i}
          style={{
            display: "inline-block",
            opacity: k,
            filter: `blur(${(1 - k) * 10}px)`,
            transform: `translateY(${(1 - k) * 14}px)`,
          }}
        >
          {c}
        </span>
      );
    })}
  </span>
);

/** A word that slams in: slight overscale + blur, settles in 0.3 s. */
const Slam: React.FC<{
  t: number;
  at: number;
  children: React.ReactNode;
  style?: React.CSSProperties;
}> = ({ t, at, children, style }) => {
  const k = kf(t, [at, at + 0.32], [0, 1]);
  return (
    <span
      style={{
        display: "inline-block",
        opacity: kf(t, [at, at + 0.08], [0, 1], Easing.linear),
        transform: `scale(${1.12 - 0.12 * k}) translateY(${(1 - k) * 10}px)`,
        filter: `blur(${(1 - k) * 12}px)`,
        ...style,
      }}
    >
      {children}
    </span>
  );
};

const Panel: React.FC<{
  accent: string;
  style?: React.CSSProperties;
  children: React.ReactNode;
}> = ({ accent, style, children }) => (
  <div
    style={{
      position: "absolute",
      background: "rgba(5,6,6,0.88)",
      border: `1px solid ${accent}55`,
      borderRadius: 14,
      boxShadow: `0 30px 80px rgba(0,0,0,0.65), 0 0 0 1px rgba(0,0,0,0.6)`,
      backdropFilter: "blur(14px)",
      ...style,
    }}
  >
    {children}
  </div>
);

const Eyebrow: React.FC<{
  children: React.ReactNode;
  color?: string;
  style?: React.CSSProperties;
}> = ({ children, color = ACC, style }) => (
  <div
    style={{
      fontFamily: MONO,
      fontWeight: 700,
      fontSize: 19,
      letterSpacing: "0.28em",
      color,
      textTransform: "uppercase",
      ...style,
    }}
  >
    {children}
  </div>
);

// ---------- backdrop ------------------------------------------------------

const Grid: React.FC<{ t: number; opacity: number }> = ({ t, opacity }) => (
  <AbsoluteFill style={{ opacity }}>
    <AbsoluteFill
      style={{
        backgroundImage:
          "linear-gradient(rgba(255,255,255,0.045) 1px, transparent 1px), linear-gradient(90deg, rgba(255,255,255,0.045) 1px, transparent 1px)",
        backgroundSize: "96px 96px",
        backgroundPosition: `${t * 7}px ${t * 4}px`,
        maskImage:
          "radial-gradient(ellipse 70% 65% at 40% 50%, black 20%, transparent 80%)",
        WebkitMaskImage:
          "radial-gradient(ellipse 70% 65% at 40% 50%, black 20%, transparent 80%)",
      }}
    />
    <AbsoluteFill
      style={{
        background: `radial-gradient(circle at ${30 + Math.sin(t * 0.4) * 6}% ${45 + Math.cos(t * 0.3) * 6}%, rgba(180,255,0,0.10), transparent 45%)`,
      }}
    />
  </AbsoluteFill>
);

// ---------- 1. opening ------------------------------------------------------

const Opening: React.FC<{ t: number }> = ({ t }) => {
  const V = TL.videoIn;
  const cmd = "kill -9 $(pgrep alert-engine)";
  const typed = Math.floor(kf(t, [0.35, 1.65], [0, cmd.length], Easing.linear));
  const killed = t >= 2.05;
  const up = kf(t, [2.45, 3.1], [0, 1]);
  const exit = kf(t, [V - 0.75, V - 0.1], [0, 1], IN);
  const flash =
    t > 2.42 ? kf(t, [2.42, 2.5, 2.9], [0, 0.22, 0], Easing.linear) : 0;
  return (
    <AbsoluteFill>
      <Grid t={t} opacity={kf(t, [0, 1.2], [0, 1]) * (1 - exit)} />
      <AbsoluteFill
        style={{ background: RED, opacity: flash, mixBlendMode: "screen" }}
      />
      <AbsoluteFill
        style={{
          opacity: 1 - exit,
          transform: `translateY(${-70 * exit}px)`,
          filter: `blur(${exit * 10}px)`,
        }}
      >
        {/* terminal line: the hook */}
        <div
          style={{
            position: "absolute",
            left: 160,
            top: interpolate(up, [0, 1], [440, 214]),
            fontFamily: MONO,
            fontSize: interpolate(up, [0, 1], [44, 24]),
            color: TEXT,
            opacity: interpolate(up, [0, 1], [1, 0.55]),
            lineHeight: 1.5,
          }}
        >
          <div>
            <span style={{ color: ACC }}>$ </span>
            {cmd.slice(0, typed)}
            <span
              style={{
                opacity: !killed && Math.floor(t * 2.2) % 2 === 0 ? 1 : 0,
                color: ACC,
              }}
            >
              ▍
            </span>
          </div>
          <div style={{ color: RED, opacity: killed ? 1 : 0 }}>
            [1]+
            Killed&nbsp;&nbsp;&nbsp;&nbsp;alert-engine&nbsp;&nbsp;(mid-write)
          </div>
        </div>
        {/* title */}
        <div style={{ position: "absolute", left: 160, top: 382 }}>
          <div style={{ opacity: kf(t, [2.5, 2.9], [0, 1]) }}>
            <Eyebrow>Twelve Data Hackathon · Backend track</Eyebrow>
          </div>
          <div
            style={{
              fontFamily: MONO,
              fontWeight: 800,
              fontSize: 96,
              lineHeight: 1.08,
              color: "#fff",
              marginTop: 26,
              letterSpacing: "-0.02em",
            }}
          >
            <div>
              <CharBlur text="Alerts stored " t={t} at={2.6} />
              <CharBlur
                text="exactly once."
                t={t}
                at={2.6 + 14 * 0.028}
                color={ACC}
              />
            </div>
            <div>
              <CharBlur text="Even after kill -9." t={t} at={3.45} />
            </div>
          </div>
          <div
            style={{
              fontFamily: SANS,
              fontSize: 30,
              color: DIM,
              marginTop: 34,
              opacity: kf(t, [4.25, 4.8], [0, 1]),
              transform: `translateY(${kf(t, [4.25, 4.8], [12, 0])}px)`,
            }}
          >
            A real-time alert engine in Go, with its own chaos lab and an
            independent oracle.
          </div>
          <div
            style={{
              marginTop: 40,
              height: 2,
              width: kf(t, [4.5, 5.4], [0, 340]),
              background: ACC,
            }}
          />
        </div>
      </AbsoluteFill>
    </AbsoluteFill>
  );
};

// ---------- 2. the recorded take + camera on top of it ---------------------

const videoLook = (t: number) => {
  // punch-ins towards the action, and push-backs when a takeover owns the screen
  const fire = kf(
    t,
    [TL.fired - 0.1, TL.fired + 0.7, TL.firedOut - 0.4, TL.firedOut + 0.4],
    [0, 1, 1, 0],
    IO,
  );
  const brk = kf(
    t,
    [
      TL.breakIn - 0.1,
      TL.breakIn + 0.5,
      TL.breakOut - 0.15,
      TL.breakOut + 0.35,
    ],
    [0, 1, 1, 0],
    IO,
  );
  const kill = kf(
    t,
    [TL.killsIn, TL.killsIn + 1.4, TL.killsOut - 1, TL.killsOut],
    [0, 1, 1, 0],
    IO,
  );
  const ver = kf(
    t,
    [
      TL.verdictIn - 0.1,
      TL.verdictIn + 0.6,
      TL.verdictOut - 0.45,
      TL.verdictOut + 0.35,
    ],
    [0, 1, 1, 0],
    IO,
  );
  const close = kf(t, [TL.closeAt - 0.25, TL.closeAt + 0.9], [0, 1], IO);
  const open = kf(t, [TL.videoIn - 0.2, TL.videoIn + 1.4], [1, 0]);
  const scale =
    (1 + 0.16 * open) *
    (1 + 0.035 * fire + 0.03 * kill + 0.06 * brk - 0.06 * ver);
  const dim = Math.max(brk * 0.85, ver * 0.8);
  const blur = Math.max(brk * 10, ver * 8);
  return { scale, dim, blur, close, fire, kill };
};

const Take: React.FC<{ t: number }> = ({ t }) => {
  const V = TL.videoIn;
  const { scale, dim, blur, close, fire, kill } = videoLook(t);
  // opening reveal: a lime line draws across, then splits open
  const line = kf(t, [V - 0.6, V - 0.18], [0, 1], IO);
  const open = kf(t, [V - 0.2, V + 0.55], [0, 1], OUT);
  const half = 50 * (1 - open);
  // closing: shrink into a card on the right
  const cs = interpolate(close, [0, 1], [1, 0.36]);
  const cx = interpolate(close, [0, 1], [0, 500]);
  const cy = interpolate(close, [0, 1], [0, 40]);
  const toStill = kf(
    t,
    [TL.closeAt - 0.15, TL.closeAt + 0.25],
    [0, 1],
    Easing.linear,
  );
  const origin = fire > 0.01 ? "62% 62%" : kill > 0.01 ? "50% 30%" : "50% 50%";
  return (
    <AbsoluteFill>
      <AbsoluteFill
        style={{
          transform: `translate(${cx}px, ${cy}px) scale(${cs})`,
          borderRadius: close * 28,
          overflow: "hidden",
          outline:
            close > 0.01
              ? `${2 / cs}px solid rgba(180,255,0,${0.55 * close})`
              : undefined,
          boxShadow: close > 0.01 ? "0 60px 140px rgba(0,0,0,0.8)" : undefined,
          clipPath: open < 1 ? `inset(${half}% 0 ${half}% 0)` : undefined,
        }}
      >
        <AbsoluteFill
          style={{
            transform: `scale(${scale})`,
            transformOrigin: origin,
            filter: blur > 0.05 ? `blur(${blur}px)` : undefined,
          }}
        >
          <Sequence
            from={Math.round((V - 0.2) * FPS)}
            durationInFrames={Math.round((TL.closeAt + 0.6 - V) * FPS)}
            layout="none"
          >
            <AbsoluteFill style={{ opacity: 1 - toStill }}>
              <OffthreadVideo
                src={staticFile("base.mp4")}
                muted
                startFrom={Math.round((V - 0.2 - TL.off) * FPS)}
              />
            </AbsoluteFill>
          </Sequence>
          <Img
            src={staticFile("verdict.png")}
            style={{
              position: "absolute",
              inset: 0,
              width: "100%",
              height: "100%",
              opacity: toStill,
            }}
          />
        </AbsoluteFill>
        <AbsoluteFill style={{ background: "#000", opacity: dim }} />
      </AbsoluteFill>
      {/* the lime line that opens the take */}
      {open < 1 && (
        <>
          <div
            style={{
              position: "absolute",
              left: 960 - 960 * line,
              width: 1920 * line,
              top: `${half}%`,
              height: 2,
              background: ACC,
              opacity: 1 - open * 0.6,
              boxShadow: `0 0 18px ${ACC}`,
            }}
          />
          <div
            style={{
              position: "absolute",
              left: 960 - 960 * line,
              width: 1920 * line,
              top: `${100 - half}%`,
              height: 2,
              background: ACC,
              opacity: 1 - open * 0.6,
              boxShadow: `0 0 18px ${ACC}`,
            }}
          />
        </>
      )}
    </AbsoluteFill>
  );
};

// ---------- 3. chapter tags --------------------------------------------------

const Chapter: React.FC<{
  t: number;
  at: number;
  n: string;
  label: string;
}> = ({ t, at, n, label }) => {
  const inK = kf(t, [at, at + 0.5], [0, 1]);
  const outK = kf(t, [at + 3.0, at + 3.35], [0, 1], IN);
  if (t < at || outK >= 1) return null;
  return (
    <div
      style={{
        position: "absolute",
        left: 56,
        bottom: 56,
        display: "flex",
        alignItems: "stretch",
        opacity: 1 - outK,
        transform: `translateY(${outK * 16}px)`,
      }}
    >
      <div
        style={{
          background: ACC,
          color: "#000",
          fontFamily: MONO,
          fontWeight: 800,
          fontSize: 26,
          padding: "14px 18px",
          transform: `scaleY(${inK})`,
        }}
      >
        {n}
      </div>
      <div style={{ overflow: "hidden", width: 420 * inK }}>
        <div
          style={{
            background: "rgba(5,6,6,0.9)",
            border: "1px solid #1c1e1f",
            borderLeft: "none",
            color: "#fff",
            fontFamily: SANS,
            fontWeight: 600,
            fontSize: 28,
            padding: "13px 24px",
            whiteSpace: "nowrap",
            width: 420,
            boxSizing: "border-box",
          }}
        >
          {label}
        </div>
      </div>
    </div>
  );
};

// ---------- 4. RULE FIRED callout ------------------------------------------

const Fired: React.FC<{ t: number }> = ({ t }) => {
  const a = TL.fired;
  if (t < a - 0.05 || t > TL.firedOut + 0.5) return null;
  const inK = kf(t, [a, a + 0.55], [0, 1]);
  const outK = kf(t, [TL.firedOut - 0.1, TL.firedOut + 0.35], [0, 1], IN);
  const ring = (t - a) % 1.2;
  // sparkline: price drifts under the 50,000 level, crosses once, stays above
  const pts: [number, number][] = [];
  for (let i = 0; i <= 60; i++) {
    const x = i * 5.2;
    const base =
      i < 22
        ? 70 - i * 0.9
        : i < 28
          ? 50 - (i - 22) * 6
          : 16 + Math.sin(i * 0.9) * 6;
    pts.push([x, base + Math.sin(i * 1.7) * 4]);
  }
  const d = pts
    .map(([x, y], i) => `${i ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)}`)
    .join(" ");
  const draw = kf(t, [a - 0.2, a + 3.6], [0, 1], Easing.bezier(0.3, 0, 0.3, 1));
  const cross = pts[25];
  const dot = kf(t, [a + 0.6, a + 0.95], [0, 1]);
  const noRep = kf(t, [44.0, 44.4], [0, 1]);
  return (
    <Panel
      accent={ACC}
      style={{
        left: 56,
        bottom: 56,
        width: 900,
        padding: "30px 36px",
        opacity: inK * (1 - outK),
        transform: `translateY(${(1 - inK) * 40 + outK * 30}px)`,
      }}
    >
      <div
        style={{
          position: "absolute",
          left: 0,
          top: 0,
          height: 2,
          width: `${inK * 100}%`,
          background: ACC,
        }}
      />
      <div style={{ display: "flex", gap: 36 }}>
        <div style={{ flex: 1 }}>
          <Eyebrow style={{ fontSize: 16 }}>03 · live rule</Eyebrow>
          <div style={{ position: "relative", marginTop: 12 }}>
            <div
              style={{
                position: "absolute",
                left: -8,
                top: 6,
                width: 26,
                height: 26,
                borderRadius: 13,
                border: `2px solid ${ACC}`,
                opacity: 1 - ring / 1.2,
                transform: `scale(${1 + ring * 2.2})`,
              }}
            />
            <Slam
              t={t}
              at={a}
              style={{
                fontFamily: MONO,
                fontWeight: 800,
                fontSize: 70,
                color: ACC,
                letterSpacing: "-0.01em",
                paddingLeft: 30,
              }}
            >
              <span
                style={{
                  position: "absolute",
                  left: 0,
                  top: 30,
                  width: 12,
                  height: 12,
                  borderRadius: 6,
                  background: ACC,
                }}
              />
              RULE FIRED
            </Slam>
          </div>
          <div
            style={{
              fontFamily: MONO,
              fontSize: 22,
              color: "#fff",
              marginTop: 10,
              opacity: kf(t, [a + 0.3, a + 0.7], [0, 1]),
            }}
          >
            EVAL:BTC/USD crosses above{" "}
            <span style={{ color: ACC }}>50,000</span>
          </div>
          <div
            style={{
              fontFamily: SANS,
              fontWeight: 500,
              fontSize: 32,
              color: "#fff",
              marginTop: 22,
              lineHeight: 1.3,
            }}
          >
            <Slam t={t} at={TL.firedLines[0][0] as number}>
              {TL.firedLines[0][1]}
            </Slam>{" "}
            <Slam
              t={t}
              at={TL.firedLines[1][0] as number}
              style={{ color: DIM }}
            >
              {TL.firedLines[1][1]}
            </Slam>
          </div>
        </div>
        <div style={{ width: 320, paddingTop: 8 }}>
          <svg width={320} height={150} viewBox="-6 -10 324 150">
            <line
              x1={0}
              x2={312}
              y1={44}
              y2={44}
              stroke={DIM}
              strokeDasharray="4 6"
              strokeWidth={1.5}
            />
            <text
              x={312}
              y={36}
              fill={DIM}
              fontFamily={MONO}
              fontSize={13}
              textAnchor="end"
            >
              50,000
            </text>
            <path
              d={d}
              fill="none"
              stroke="#fff"
              strokeWidth={2.4}
              pathLength={1}
              strokeDasharray={1}
              strokeDashoffset={1 - draw}
              strokeLinejoin="round"
            />
            <circle cx={cross[0]} cy={44} r={9 * dot} fill={ACC} />
            <circle
              cx={cross[0]}
              cy={44}
              r={9 + 22 * dot}
              fill="none"
              stroke={ACC}
              strokeWidth={2}
              opacity={(1 - dot) * 0.9}
            />
            <text
              x={cross[0] + 2}
              y={118}
              fill={ACC}
              fontFamily={MONO}
              fontWeight={700}
              fontSize={16}
              textAnchor="middle"
              opacity={dot}
            >
              1 alert
            </text>
            <line
              x1={cross[0]}
              x2={cross[0]}
              y1={56}
              y2={100}
              stroke={ACC}
              strokeWidth={1.5}
              opacity={dot * 0.6}
            />
            <text
              x={250}
              y={118}
              fill={DIM}
              fontFamily={MONO}
              fontSize={15}
              textAnchor="middle"
              opacity={noRep}
            >
              no repeats
            </text>
          </svg>
        </div>
      </div>
    </Panel>
  );
};

// ---------- 5. "what happens when things break?" --------------------------

const Break: React.FC<{ t: number }> = ({ t }) => {
  if (t < TL.breakIn || t > TL.breakOut + 0.3) return null;
  const W = TL.breakWords as [number, string][];
  const wipe = kf(
    t,
    [TL.breakOut - 0.4, TL.breakOut - 0.08, TL.breakOut + 0.25],
    [0, 1, 2],
    IO,
  );
  const crack = kf(t, [W[4][0], W[4][0] + 0.3], [0, 1]);
  const textOut = kf(
    t,
    [TL.breakOut - 0.35, TL.breakOut - 0.15],
    [0, 1],
    Easing.linear,
  );
  return (
    <AbsoluteFill>
      <AbsoluteFill style={{ opacity: 1 - textOut }}>
        <div style={{ position: "absolute", left: 160, top: 300 }}>
          <div
            style={{ opacity: kf(t, [TL.breakIn, TL.breakIn + 0.4], [0, 1]) }}
          >
            <Eyebrow color={RED}>04 · Chaos lab</Eyebrow>
          </div>
          <div
            style={{
              fontFamily: SANS,
              fontSize: 44,
              color: DIM,
              marginTop: 26,
            }}
          >
            <Slam t={t} at={W[0][0]}>
              {W[0][1]}
            </Slam>{" "}
            <Slam t={t} at={W[1][0]} style={{ color: "#fff" }}>
              {W[1][1]}
            </Slam>
          </div>
          <div
            style={{
              fontFamily: MONO,
              fontWeight: 800,
              fontSize: 124,
              lineHeight: 1.04,
              color: "#fff",
              marginTop: 30,
              letterSpacing: "-0.03em",
            }}
          >
            <div>
              <Slam t={t} at={W[2][0]}>
                {W[2][1]}
              </Slam>
            </div>
            <div>
              <Slam t={t} at={W[3][0]}>
                {W[3][1]}
              </Slam>{" "}
              <Slam t={t} at={W[4][0]} style={{ color: RED }}>
                {W[4][1]}
              </Slam>
            </div>
          </div>
        </div>
        <div
          style={{
            position: "absolute",
            left: 0,
            top: 812,
            height: 3,
            width: 1920 * crack,
            background: RED,
            boxShadow: `0 0 24px ${RED}`,
          }}
        />
      </AbsoluteFill>
      {/* red wipe back into the take */}
      {wipe > 0 && wipe < 2 && (
        <div
          style={{
            position: "absolute",
            top: 0,
            bottom: 0,
            left: wipe <= 1 ? 0 : `${(wipe - 1) * 100}%`,
            width: wipe <= 1 ? `${wipe * 100}%` : `${(2 - wipe) * 100}%`,
            background: RED,
          }}
        />
      )}
    </AbsoluteFill>
  );
};

// ---------- 6. kills HUD -----------------------------------------------------

const Kills: React.FC<{ t: number }> = ({ t }) => {
  if (t < TL.killsIn || t > TL.killsOut + 0.4) return null;
  const K = TL.kills as number[];
  const n = K.filter((k) => t >= k).length;
  const last = n ? K[n - 1] : -10;
  const flash = kf(
    t,
    [last, last + 0.05, last + 0.45],
    [0, 1, 0],
    Easing.linear,
  );
  const inK = kf(t, [TL.killsIn + 0.2, TL.killsIn + 0.8], [0, 1]);
  const outK = kf(t, [TL.killsOut - 0.2, TL.killsOut + 0.25], [0, 1], IN);
  const done = kf(t, [K[K.length - 1] + 0.9, K[K.length - 1] + 1.3], [0, 1]);
  const bump = kf(t, [last, last + 0.3], [1.18, 1]);
  return (
    <AbsoluteFill>
      {/* every kill: the frame itself flashes red at the edges */}
      <AbsoluteFill
        style={{
          boxShadow: `inset 0 0 ${160 + 60 * flash}px rgba(255,33,67,${0.75 * flash})`,
        }}
      />
      <div
        style={{
          position: "absolute",
          left: 0,
          right: 0,
          top: 0,
          height: 4,
          background: RED,
          opacity: flash,
        }}
      />
      <div
        style={{
          position: "absolute",
          left: 0,
          right: 0,
          bottom: 0,
          height: 4,
          background: RED,
          opacity: flash,
        }}
      />
      <Panel
        accent={RED}
        style={{
          right: 56,
          bottom: 56,
          width: 560,
          padding: "26px 32px",
          opacity: inK * (1 - outK),
          transform: `translateY(${(1 - inK) * 40 + outK * 30}px)`,
        }}
      >
        <div
          style={{
            position: "absolute",
            left: 0,
            top: 0,
            height: 2,
            width: `${inK * 100}%`,
            background: RED,
          }}
        />
        <Eyebrow color={DIM} style={{ fontSize: 15, letterSpacing: "0.22em" }}>
          Chaos run · seed 7 · 240,000 ticks
        </Eyebrow>
        <div
          style={{
            display: "flex",
            alignItems: "baseline",
            gap: 18,
            marginTop: 10,
          }}
        >
          <div
            style={{
              fontFamily: MONO,
              fontWeight: 800,
              fontSize: 48,
              color: RED,
            }}
          >
            kill -9
          </div>
          <div
            style={{
              fontFamily: MONO,
              fontWeight: 800,
              fontSize: 112,
              color: "#fff",
              lineHeight: 1,
              transform: `scale(${bump})`,
              transformOrigin: "left bottom",
            }}
          >
            ×{n}
          </div>
          <div style={{ fontFamily: MONO, fontSize: 34, color: DIM }}>/ 8</div>
        </div>
        <div style={{ display: "flex", gap: 8, marginTop: 18 }}>
          {K.map((k, i) => {
            const on = kf(t, [k, k + 0.25], [0, 1]);
            return (
              <div
                key={i}
                style={{
                  flex: 1,
                  height: 10,
                  borderRadius: 2,
                  background: on > 0 ? (on < 0.5 ? "#fff" : RED) : "#1c1e1f",
                }}
              />
            );
          })}
        </div>
        <div
          style={{
            fontFamily: MONO,
            fontSize: 20,
            marginTop: 18,
            color: TEXT,
            minHeight: 28,
          }}
        >
          {n > 0 && done < 0.5 && (
            <span>
              <span style={{ color: RED }}>KILL {n}</span>&nbsp;{" "}
              {n % 2 ? "torn mid-write" : "killed"} → <span style={{ color: ACC }}>restored</span>
            </span>
          )}
          {done >= 0.5 && (
            <span style={{ color: ACC, fontWeight: 700 }}>
              ✓ 8 / 8 kills survived · 0 lost so far
            </span>
          )}
        </div>
      </Panel>
    </AbsoluteFill>
  );
};

// ---------- 7. verdict -------------------------------------------------------

const Counter: React.FC<{
  t: number;
  at: number;
  label: string;
  who: string;
}> = ({ t, at, label, who }) => {
  const k = kf(t, [at, at + 1.3], [0, 1], Easing.bezier(0.2, 0.7, 0.2, 1));
  return (
    <div
      style={{
        opacity: kf(t, [at - 0.25, at + 0.1], [0, 1]),
        textAlign: "left",
      }}
    >
      <Eyebrow color={DIM} style={{ fontSize: 17 }}>
        {who}
      </Eyebrow>
      <div
        style={{
          fontFamily: MONO,
          fontWeight: 800,
          fontSize: 112,
          color: "#fff",
          lineHeight: 1.05,
          fontVariantNumeric: "tabular-nums",
        }}
      >
        {fmt(TL.expected * k)}
      </div>
      <div style={{ fontFamily: SANS, fontSize: 24, color: DIM }}>{label}</div>
    </div>
  );
};

const ZeroCard: React.FC<{
  t: number;
  at: number;
  label: string;
  sub: string;
  idx: number;
}> = ({ t, at, label, sub, idx }) => {
  const landed = t >= at;
  const k = kf(t, [at, at + 0.35], [0, 1]);
  const appear = kf(
    t,
    [TL.verdictIn + 0.5 + idx * 0.12, TL.verdictIn + 1.0 + idx * 0.12],
    [0, 1],
  );
  const roll = Math.floor(hash(Math.floor((t * FPS) / 2) + idx * 31) * 10);
  return (
    <div
      style={{
        width: 440,
        height: 330,
        boxSizing: "border-box",
        borderRadius: 16,
        border: `2px solid ${landed ? ACC : "#2a2d2e"}`,
        background: landed ? "rgba(180,255,0,0.06)" : "rgba(10,11,11,0.8)",
        padding: "26px 32px",
        opacity: appear,
        transform: `translateY(${(1 - appear) * 30}px) scale(${landed ? 1.05 - 0.05 * k : 1})`,
        position: "relative",
        overflow: "hidden",
      }}
    >
      <Eyebrow color={landed ? ACC : DIM} style={{ fontSize: 22 }}>
        {label}
      </Eyebrow>
      <div
        style={{
          fontFamily: MONO,
          fontWeight: 800,
          fontSize: 190,
          lineHeight: 1,
          marginTop: 8,
          color: landed ? ACC : "#3a3e40",
          filter: landed ? `blur(${(1 - k) * 10}px)` : "blur(1.5px)",
        }}
      >
        {landed ? 0 : roll}
      </div>
      <div
        style={{
          fontFamily: SANS,
          fontSize: 22,
          color: landed ? "#fff" : DIM,
          marginTop: 6,
        }}
      >
        {landed ? "✓ verified · " : ""}
        {sub}
      </div>
    </div>
  );
};

const Verdict: React.FC<{ t: number }> = ({ t }) => {
  if (t < TL.verdictIn - 0.1 || t > TL.verdictOut + 0.4) return null;
  const outK = kf(t, [TL.verdictOut - 0.4, TL.verdictOut + 0.2], [0, 1], IN);
  const eq = kf(t, [TL.countB + 1.15, TL.countB + 1.5], [0, 1]);
  const match = kf(t, [TL.countB + 1.3, TL.countB + 1.6], [0, 1]);
  const Z = TL.zeros as number[];
  return (
    <AbsoluteFill
      style={{ opacity: 1 - outK, transform: `scale(${1 - 0.04 * outK})` }}
    >
      <div
        style={{
          position: "absolute",
          left: 160,
          top: 120,
          opacity: kf(t, [TL.verdictIn, TL.verdictIn + 0.4], [0, 1]),
        }}
      >
        <Eyebrow>05 · The oracle's verdict</Eyebrow>
      </div>
      <div
        style={{
          position: "absolute",
          left: 160,
          right: 160,
          top: 190,
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
        }}
      >
        <Counter
          t={t}
          at={TL.countA}
          who="Oracle · expected"
          label="alerts that must exist"
        />
        <div
          style={{
            fontFamily: MONO,
            fontWeight: 800,
            fontSize: 110,
            color: ACC,
            opacity: eq,
            transform: `scale(${1.3 - 0.3 * eq})`,
          }}
        >
          =
        </div>
        <Counter
          t={t}
          at={TL.countB}
          who="Engine · stored"
          label="alerts the engine wrote"
        />
      </div>
      <div
        style={{
          position: "absolute",
          left: 160,
          right: 160,
          top: 404,
          height: 2,
          background: `linear-gradient(90deg, ${ACC}, ${ACC})`,
          transformOrigin: "left",
          transform: `scaleX(${match})`,
        }}
      />
      <div
        style={{
          position: "absolute",
          left: 160,
          right: 160,
          top: 470,
          display: "flex",
          justifyContent: "space-between",
        }}
      >
        <ZeroCard
          t={t}
          at={Z[0]}
          idx={0}
          label="Lost"
          sub="expected, never stored"
        />
        <ZeroCard
          t={t}
          at={Z[1]}
          idx={1}
          label="Duplicated"
          sub="stored more than once"
        />
        <ZeroCard
          t={t}
          at={Z[2]}
          idx={2}
          label="Extra"
          sub="stored, never expected"
        />
      </div>
    </AbsoluteFill>
  );
};

// ---------- 8. closing -------------------------------------------------------

const Closing: React.FC<{ t: number }> = ({ t }) => {
  const C = TL.closeAt;
  if (t < C - 0.3) return null;
  const end = kf(t, [TL.total - 0.7, TL.total - 0.05], [0, 1], Easing.linear);
  const stats: [string, string][] = [
    ["21,066", "alerts"],
    ["8", "kills"],
    ["0", "lost"],
    ["0", "duplicated"],
    ["0", "extra"],
  ];
  return (
    <AbsoluteFill style={{ opacity: 1 - end }}>
      <Grid t={t} opacity={kf(t, [C - 0.3, C + 0.8], [0, 0.8])} />
      <div style={{ position: "absolute", left: 140, top: 238, width: 960 }}>
        <div style={{ opacity: kf(t, [C + 0.35, C + 0.8], [0, 1]) }}>
          <Eyebrow>Twelve Data Hackathon 2026 · Backend track</Eyebrow>
        </div>
        <div
          style={{
            fontFamily: MONO,
            fontWeight: 800,
            fontSize: 84,
            lineHeight: 1.08,
            color: "#fff",
            marginTop: 22,
            letterSpacing: "-0.02em",
          }}
        >
          <div>
            <CharBlur text="Exactly-once alerts" t={t} at={C + 0.45} />
          </div>
          <div>
            <CharBlur text="for " t={t} at={C + 0.95} />
            <CharBlur
              text="Twelve Data."
              t={t}
              at={C + 0.95 + 4 * 0.028}
              color={ACC}
            />
          </div>
        </div>
        <div
          style={{
            display: "flex",
            gap: 28,
            marginTop: 34,
            fontFamily: MONO,
            fontSize: 22,
          }}
        >
          {stats.map(([v, l], i) => {
            const k = kf(t, [C + 1.6 + i * 0.1, C + 2.0 + i * 0.1], [0, 1]);
            return (
              <div
                key={l}
                style={{
                  opacity: k,
                  transform: `translateY(${(1 - k) * 10}px)`,
                }}
              >
                <span style={{ color: i < 2 ? "#fff" : ACC, fontWeight: 800 }}>
                  {v}
                </span>{" "}
                <span style={{ color: DIM }}>{l}</span>
              </div>
            );
          })}
        </div>
        <div
          style={{
            marginTop: 56,
            opacity: kf(t, [C + 2.3, C + 2.8], [0, 1]),
            transform: `translateY(${kf(t, [C + 2.3, C + 2.8], [12, 0])}px)`,
          }}
        >
          <Eyebrow color={DIM} style={{ fontSize: 16 }}>
            Team
          </Eyebrow>
          <div
            style={{
              fontFamily: SANS,
              fontWeight: 600,
              fontSize: 40,
              color: "#fff",
              marginTop: 8,
            }}
          >
            {TL.team}
          </div>
        </div>
        <div
          style={{
            marginTop: 40,
            display: "inline-flex",
            alignItems: "center",
            gap: 16,
            border: `1px solid ${ACC}88`,
            borderRadius: 10,
            padding: "16px 22px",
            background: "rgba(180,255,0,0.05)",
            opacity: kf(t, [C + 2.8, C + 3.3], [0, 1]),
            transform: `translateY(${kf(t, [C + 2.8, C + 3.3], [12, 0])}px)`,
          }}
        >
          <svg width={30} height={30} viewBox="0 0 16 16" fill="#fff">
            <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z" />
          </svg>
          <span style={{ fontFamily: MONO, fontSize: 22, color: "#fff", whiteSpace: "nowrap" }}>
            {TL.repo}
          </span>
        </div>
        <div
          style={{
            marginTop: 22,
            fontFamily: MONO,
            fontSize: 19,
            color: DIM,
            opacity: kf(t, [C + 3.3, C + 3.8], [0, 1]),
          }}
        >
          go run . demo · go run . chaos · go test ./...
        </div>
      </div>
    </AbsoluteFill>
  );
};

// ---------- composition ------------------------------------------------------

export const Edit: React.FC = () => {
  const frame = useCurrentFrame();
  const t = frame / FPS;
  return (
    <AbsoluteFill style={{ background: "#000", fontFamily: SANS }}>
      {t >= TL.videoIn - 0.7 && <Take t={t} />}
      {t < TL.videoIn + 0.2 && <Opening t={t} />}
      {(TL.chapters as [number, string, string][]).map(([at, n, l]) => (
        <Chapter key={n} t={t} at={at} n={n} label={l} />
      ))}
      <Fired t={t} />
      <Break t={t} />
      <Kills t={t} />
      <Verdict t={t} />
      <Closing t={t} />
      {/* finishing: vignette + light film grain */}
      <AbsoluteFill
        style={{
          background:
            "radial-gradient(ellipse 85% 80% at 50% 50%, transparent 55%, rgba(0,0,0,0.5) 100%)",
          pointerEvents: "none",
        }}
      />
      <AbsoluteFill
        style={{ overflow: "hidden", opacity: 0.07, mixBlendMode: "overlay" }}
      >
        <Img
          src={staticFile("grain.png")}
          style={{
            position: "absolute",
            width: 2400,
            height: 1350,
            left: -Math.floor(hash(frame) * 400),
            top: -Math.floor(hash(frame + 7) * 240),
            imageRendering: "pixelated",
          }}
        />
      </AbsoluteFill>
    </AbsoluteFill>
  );
};
