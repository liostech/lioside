// Standalone browser/WebView entrypoint that hosts Lioslab's Robot3DPanel
// and bridges live hardware state, sensors, camera frames, and scene.tsx with Lioside's Go server.

import { defaultRobotScene, type BenchUpdate, type PartInstance, type RobotScene } from "@lioslab/sdk";
import { Robot3DPanel } from "./robot3d.ts";

interface PixelFrameJSON {
  part: string;
  id: string;
  width: number;
  height: number;
  rgbaBase64: string;
}

interface StateSnapshot {
  scene: RobotScene | null;
  parts: PartInstance[];
  board: string;
  running: boolean;
  simTimeMs: number;
  sketchExcerpt: string;
  shown?: Record<string, Record<string, string | number>>;
  pixels?: PixelFrameJSON[];
}

function decodeBase64RGBA(b64: string): Uint8ClampedArray {
  const bin = atob(b64);
  const out = new Uint8ClampedArray(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function toBenchUpdate(shown?: Record<string, Record<string, string | number>>, pixels?: PixelFrameJSON[]): BenchUpdate {
  const pixList = (pixels ?? []).map((p) => ({
    part: p.part,
    id: p.id,
    width: p.width,
    height: p.height,
    rgba: decodeBase64RGBA(p.rgbaBase64),
  }));
  return {
    shown: shown ?? {},
    pixels: pixList,
    warnings: {},
  };
}

async function boot(): Promise<void> {
  const root = document.getElementById("root")!;
  let snapshot: StateSnapshot = {
    scene: defaultRobotScene("obstacle"),
    parts: [],
    board: "esp32s3",
    running: false,
    simTimeMs: 0,
    sketchExcerpt: "",
  };

  try {
    const res = await fetch("/api/state", { cache: "no-store" });
    if (res.ok) {
      const data = (await res.json()) as Partial<StateSnapshot>;
      snapshot = {
        scene: data.scene ?? defaultRobotScene("obstacle"),
        parts: Array.isArray(data.parts) ? data.parts : [],
        board: data.board || "esp32s3",
        running: !!data.running,
        simTimeMs: typeof data.simTimeMs === "number" ? data.simTimeMs : 0,
        sketchExcerpt: data.sketchExcerpt || "",
        shown: data.shown,
        pixels: data.pixels,
      };
    }
  } catch (err) {
    console.warn("[lioside-3d] initial state fetch failed:", err);
  }

  let sceneSaveTimer: number | null = null;
  let lastSavedCode = snapshot.scene?.code ?? "";
  let camInFlight = false;
  const sensorPending = new Map<string, { partId: string; key: string; value: number }>();
  let sensorTimer: number | null = null;

  const flushSensors = () => {
    sensorTimer = null;
    if (sensorPending.size === 0) return;
    const batch = Array.from(sensorPending.values());
    sensorPending.clear();
    void fetch("/api/sensor", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ updates: batch }),
    }).catch(() => {});
  };

  const panel = new Robot3DPanel({
    getScene: () => snapshot.scene ?? defaultRobotScene("obstacle"),
    setScene: (scene: RobotScene) => {
      snapshot.scene = scene;
      if (sceneSaveTimer !== null) window.clearTimeout(sceneSaveTimer);
      sceneSaveTimer = window.setTimeout(() => {
        sceneSaveTimer = null;
        lastSavedCode = scene.code ?? "";
        void fetch("/api/scene", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(scene),
        }).catch(() => {});
      }, 140);
    },
    getParts: () => snapshot.parts,
    getBoard: () => snapshot.board,
    getSketchExcerpt: () => snapshot.sketchExcerpt,
    isRunning: () => snapshot.running,
    onSensor: (partId, key, value) => {
      sensorPending.set(`${partId}.${key}`, { partId, key, value });
      if (sensorTimer === null) {
        sensorTimer = window.setTimeout(flushSensors, 20);
      }
    },
    onCameraFrame: (partId, jpeg, rgb) => {
      if (camInFlight || !jpeg?.length) return;
      camInFlight = true;
      const q = `partId=${encodeURIComponent(partId)}&rgb=${rgb[0]},${rgb[1]},${rgb[2]}`;
      void fetch(`/api/camera?${q}`, {
        method: "POST",
        headers: { "Content-Type": "image/jpeg" },
        body: jpeg,
      })
        .catch(() => {})
        .finally(() => {
          camInFlight = false;
        });
    },
    onSpawnBenchPart: (type: string) => {
      try {
        const xhr = new XMLHttpRequest();
        xhr.open("POST", "/api/spawn-part", false);
        xhr.setRequestHeader("Content-Type", "application/json");
        xhr.send(JSON.stringify({ type }));
        if (xhr.status >= 200 && xhr.status < 300) {
          const parsed = JSON.parse(xhr.responseText) as { id?: string; parts?: PartInstance[] };
          if (Array.isArray(parsed.parts)) {
            snapshot.parts = parsed.parts;
          }
          return parsed.id || null;
        }
      } catch (err) {
        console.warn("[lioside-3d] spawn-part failed:", err);
      }
      return null;
    },
    onOpenSceneFile: () => {
      void fetch("/api/open-scene-file", { method: "POST" }).catch(() => {});
    },
    onLayoutChange: (mode) => {
      void fetch("/api/layout", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ mode }),
      }).catch(() => {});
    },
    onClose: () => {
      void fetch("/api/layout", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ mode: "2d" }),
      }).catch(() => {});
    },
  });

  root.replaceChildren(panel.el);

  // Strip redundant web-only chrome inside the embedded Lioside 3D panel
  // (Lioside already provides 2D/3D switcher, Split/Full, Reset, Close, and native AI Assistant).
  const topBar = panel.el.querySelector(".r3d-bar");
  if (topBar) {
    topBar.querySelector(".r3d-title")?.remove();
    topBar.querySelector(".r3d-close")?.remove();
    for (const btn of Array.from(topBar.querySelectorAll("button"))) {
      const txt = (btn.textContent ?? "").trim().toLowerCase();
      const title = (btn.getAttribute("title") ?? "").toLowerCase();
      if (
        txt === "ai prompt" ||
        txt === "split" ||
        txt === "full 3d" ||
        txt === "reset" ||
        title.includes("toggle split") ||
        title.includes("ai prompt") ||
        title.includes("close 3d")
      ) {
        btn.remove();
      }
    }
  }

  panel.setVisible(true);
  panel.setLayout("full");
  panel.syncFromProject(true);
  if (snapshot.shown || snapshot.pixels?.length) {
    panel.applyBench(toBenchUpdate(snapshot.shown, snapshot.pixels));
  }

  // Subscribe to live 60Hz Server-Sent Events from Lioside's native simulator engine.
  const connectEvents = () => {
    const es = new EventSource("/api/events");
    es.addEventListener("bench", (ev: MessageEvent) => {
      try {
        const msg = JSON.parse(ev.data) as {
          shown?: Record<string, Record<string, string | number>>;
          pixels?: PixelFrameJSON[];
          running?: boolean;
          simTimeMs?: number;
        };
        if (typeof msg.running === "boolean") snapshot.running = msg.running;
        if (typeof msg.simTimeMs === "number") panel.syncSimTime(msg.simTimeMs);
        if (msg.shown || msg.pixels?.length) {
          panel.applyBench(toBenchUpdate(msg.shown, msg.pixels));
        }
      } catch {}
    });

    es.addEventListener("project", (ev: MessageEvent) => {
      try {
        const msg = JSON.parse(ev.data) as Partial<StateSnapshot>;
        if (Array.isArray(msg.parts)) snapshot.parts = msg.parts;
        if (typeof msg.board === "string" && msg.board) snapshot.board = msg.board;
        if (typeof msg.sketchExcerpt === "string") snapshot.sketchExcerpt = msg.sketchExcerpt;
        if (typeof msg.running === "boolean") snapshot.running = msg.running;
        if (msg.scene && msg.scene.code && msg.scene.code !== lastSavedCode) {
          snapshot.scene = msg.scene;
          lastSavedCode = msg.scene.code;
          panel.setCode(msg.scene.code, msg.scene.title, false);
        } else {
          panel.syncFromProject(false);
        }
      } catch {}
    });

    es.addEventListener("clear", () => {
      panel.clearLive();
      panel.resetPose();
    });

    es.addEventListener("action", (ev: MessageEvent) => {
      try {
        const msg = JSON.parse(ev.data) as { action?: string };
        if (msg.action === "reset") panel.resetPose();
        else if (msg.action === "autobuild") panel.autoBuildFromBench();
      } catch {}
    });

    es.onerror = () => {
      // Browser EventSource auto-reconnects seamlessly.
    };
  };

  connectEvents();

  window.addEventListener("beforeunload", () => {
    panel.dispose();
  });
}

void boot();
