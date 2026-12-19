import {
  createSimulation,
  type DragCommand,
  type GraphSimulation,
  type LayoutCommand,
  type LayoutInput,
  type LayoutMessage,
  type PhysicsNode,
} from "./layout";

export type LayoutWorker = Pick<Worker, "postMessage" | "onmessage" | "onerror" | "terminate">;

export interface GraphPhysicsHandle {
  drag(kind: DragCommand["kind"], node: PhysicsNode): void;
  stop(): void;
  resume(): void;
  dispose(): void;
}

export interface GraphPhysicsOptions {
  animate: boolean;
  linkDistance?: number;
  chargeStrength?: number;
  prewarmTicks?: number;
  /** Optional custom Worker factory for testing or custom runtimes. */
  workerFactory?: () => LayoutWorker;
}

function defaultWorkerFactory(): LayoutWorker {
  return new Worker(new URL("./layout.worker.ts", import.meta.url), { type: "module" });
}

/**
 * Starts force-directed graph physics behind a single sealed `GraphPhysicsHandle`.
 * Uses a Web Worker by default and transparently falls back to an in-thread d3-force
 * simulation if worker construction or runtime messaging fails.
 */
export function startGraphPhysics(
  nodes: PhysicsNode[],
  edges: LayoutInput["edges"],
  options: GraphPhysicsOptions,
  onTick: (settled: boolean) => void,
): GraphPhysicsHandle {
  const index = new Map(nodes.map((node, i) => [node.id, i]));
  let disposed = false;
  let paused = !options.animate;
  let dragging: PhysicsNode | undefined;
  let sequence = 0;

  let worker: LayoutWorker | null = null;
  let fallbackSim: GraphSimulation | null = null;

  const stopWorker = () => {
    if (!worker) return;
    worker.onmessage = null;
    worker.onerror = null;
    worker.terminate();
    worker = null;
  };

  const stopFallback = () => {
    if (!fallbackSim) return;
    fallbackSim.stop();
    fallbackSim = null;
  };

  const startInThreadFallback = () => {
    if (disposed || fallbackSim) return;
    stopWorker();

    const sim = createSimulation(
      {
        nodeIds: nodes.map((n) => n.id),
        radii: nodes.map((n) => n.radius),
        edges,
        linkDistance: options.linkDistance,
        chargeStrength: options.chargeStrength,
      },
      nodes.map(({ x, y, vx, vy, fx, fy }) => ({ x, y, vx, vy, fx, fy })),
    );

    const warmTicks = options.prewarmTicks ?? 85;
    for (let i = 0; i < warmTicks; i += 1) {
      sim.tick();
    }
    const syncFromSim = () => {
      const simNodes = sim.nodes();
      for (let i = 0; i < nodes.length; i += 1) {
        const target = nodes[i]!;
        const sn = simNodes[i]!;
        if (target === dragging || target.fx != null) continue;
        target.x = sn.x;
        target.y = sn.y;
        target.vx = sn.vx;
        target.vy = sn.vy;
      }
    };

    syncFromSim();
    fallbackSim = sim;

    sim
      .on("tick", () => {
        if (disposed || paused) return;
        syncFromSim();
        onTick(false);
      })
      .on("end", () => {
        if (disposed) return;
        syncFromSim();
        onTick(true);
      });

    if (!paused) {
      onTick(false);
      sim.alpha(0.15).restart();
    } else {
      sim.alpha(0);
      onTick(true);
    }
  };

  const sendToWorker = (command: LayoutCommand) => {
    if (disposed || !worker) return;
    try {
      worker.postMessage(command);
    } catch {
      startInThreadFallback();
    }
  };

  try {
    const factory = options.workerFactory ?? defaultWorkerFactory;
    const w = factory();
    worker = w;

    w.onmessage = (event: MessageEvent<LayoutMessage>) => {
      if (disposed || worker !== w) return;
      const message = event.data;
      if (message.kind === "error") {
        startInThreadFallback();
        return;
      }
      if (message.sequence < sequence) return;
      if (
        message.positions.length !== nodes.length * 2 ||
        message.velocities.length !== nodes.length * 2 ||
        !message.positions.every(Number.isFinite) ||
        !message.velocities.every(Number.isFinite)
      ) {
        startInThreadFallback();
        return;
      }
      if (!paused || message.sequence === 0) {
        for (let i = 0; i < nodes.length; i += 1) {
          const node = nodes[i]!;
          if (node === dragging) continue;
          node.x = message.positions[i * 2];
          node.y = message.positions[i * 2 + 1];
          node.vx = message.velocities[i * 2];
          node.vy = message.velocities[i * 2 + 1];
        }
      }
      onTick(message.settled);
    };

    w.onerror = () => {
      if (disposed || worker !== w) return;
      startInThreadFallback();
    };

    sendToWorker({
      kind: "initialize",
      mode: options.animate ? "animate" : "paused",
      prewarmTicks: options.prewarmTicks,
      input: {
        nodeIds: nodes.map((n) => n.id),
        radii: nodes.map((n) => n.radius),
        edges,
        linkDistance: options.linkDistance,
        chargeStrength: options.chargeStrength,
      },
      states: nodes.map(({ x, y, vx, vy, fx, fy }) => ({ x, y, vx, vy, fx, fy })),
    });
  } catch {
    startInThreadFallback();
  }

  return {
    drag(kind, node) {
      if (disposed) return;
      const nodeIndex = index.get(node.id);
      if (nodeIndex === undefined) return;
      paused = false;
      dragging = kind === "drag-end" ? undefined : node;
      if (worker) {
        sendToWorker({
          kind,
          index: nodeIndex,
          x: node.x ?? 0,
          y: node.y ?? 0,
          sequence: ++sequence,
        });
      } else if (fallbackSim) {
        const simNode = fallbackSim.nodes()[nodeIndex];
        if (simNode) {
          simNode.x = node.x ?? 0;
          simNode.y = node.y ?? 0;
          simNode.vx = 0;
          simNode.vy = 0;
          simNode.fx = kind === "drag-end" ? null : node.x ?? 0;
          simNode.fy = kind === "drag-end" ? null : node.y ?? 0;
        }
        if (kind === "drag-start") {
          fallbackSim.alphaTarget(0.12).restart();
        } else if (kind === "drag-end") {
          fallbackSim.alphaTarget(0);
        }
      }
    },
    stop() {
      if (disposed) return;
      paused = true;
      if (worker) {
        sendToWorker({ kind: "stop", sequence: ++sequence });
      } else if (fallbackSim) {
        fallbackSim.stop();
      }
    },
    resume() {
      if (disposed) return;
      paused = false;
      if (worker) {
        sendToWorker({ kind: "resume", sequence: ++sequence });
      } else if (fallbackSim) {
        fallbackSim.alpha(0.2).restart();
      }
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      stopWorker();
      stopFallback();
    },
  };
}
