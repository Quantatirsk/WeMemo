import type { DragCommand, LayoutCommand, LayoutInput, LayoutMessage, PhysicsNode } from "./layout";

export type LayoutWorker = Pick<Worker, "postMessage" | "onmessage" | "onerror" | "terminate">;

export interface GraphLayoutHandle {
  drag: (kind: DragCommand["kind"], node: PhysicsNode) => void;
  stop: () => void;
  resume: () => void;
  dispose: () => void;
}

export function attachGraphLayoutWorker(
  worker: LayoutWorker,
  nodes: PhysicsNode[],
  edges: LayoutInput["edges"],
  options: {
    animate: boolean;
    linkDistance?: number;
    chargeStrength?: number;
    prewarmTicks?: number;
  },
  onTick: (settled: boolean) => void,
  onError: (error: Error) => void,
): GraphLayoutHandle {
  const index = new Map(nodes.map((node, i) => [node.id, i]));
  let sequence = 0;
  let disposed = false;
  let paused = !options.animate;
  let dragging: PhysicsNode | undefined;

  function dispose() {
    if (disposed) return;
    disposed = true;
    worker.onmessage = null;
    worker.onerror = null;
    worker.terminate();
  }

  function fail(error: Error) {
    dispose();
    onError(error);
  }

  function send(command: LayoutCommand) {
    if (disposed) return;
    try {
      worker.postMessage(command);
    } catch (error) {
      fail(error instanceof Error ? error : new Error("Layout worker communication failed"));
    }
  }

  worker.onmessage = (event: MessageEvent<LayoutMessage>) => {
    if (disposed) return;
    const message = event.data;
    if (message.kind === "error") {
      fail(new Error(message.message));
      return;
    }
    if (message.sequence < sequence) return;
    if (
      message.positions.length !== nodes.length * 2 ||
      message.velocities.length !== nodes.length * 2 ||
      !message.positions.every(Number.isFinite) ||
      !message.velocities.every(Number.isFinite)
    ) {
      fail(new Error("Invalid worker layout state"));
      return;
    }
    if (!paused || message.sequence === 0) {
      for (let i = 0; i < nodes.length; i += 1) {
        const node = nodes[i];
        if (node === dragging) continue;
        node.x = message.positions[i * 2];
        node.y = message.positions[i * 2 + 1];
        node.vx = message.velocities[i * 2];
        node.vy = message.velocities[i * 2 + 1];
      }
    }
    onTick(message.settled);
  };

  worker.onerror = () => fail(new Error("Layout worker failed"));

  send({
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

  return {
    drag(kind, node) {
      if (disposed) return;
      const nodeIndex = index.get(node.id);
      if (nodeIndex === undefined) return;
      paused = false;
      dragging = kind === "drag-end" ? undefined : node;
      send({ kind, index: nodeIndex, x: node.x ?? 0, y: node.y ?? 0, sequence: ++sequence });
    },
    stop() {
      paused = true;
      send({ kind: "stop", sequence: ++sequence });
    },
    resume() {
      paused = false;
      send({ kind: "resume", sequence: ++sequence });
    },
    dispose,
  };
}
