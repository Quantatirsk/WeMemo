import {
  forceCenter,
  forceCollide,
  forceLink,
  forceManyBody,
  forceSimulation,
  forceX,
  forceY,
  type Simulation,
  type SimulationNodeDatum,
} from "d3-force";

export interface LayoutInput {
  nodeIds: string[];
  radii: number[];
  edges: Array<{ source: string; target: string }>;
  linkDistance?: number;
  chargeStrength?: number;
}

export interface PhysicsNode extends SimulationNodeDatum {
  id: string;
  radius: number;
}

export interface LayoutNodeState {
  x?: number;
  y?: number;
  vx?: number;
  vy?: number;
  fx?: number | null;
  fy?: number | null;
}

export type GraphSimulation = Simulation<PhysicsNode, undefined>;

export interface DragCommand {
  kind: "drag-start" | "drag-move" | "drag-end";
  index: number;
  x: number;
  y: number;
  sequence: number;
}

export type LayoutCommand =
  | { kind: "initialize"; input: LayoutInput; states?: LayoutNodeState[]; mode: "animate" | "paused"; prewarmTicks?: number }
  | DragCommand
  | { kind: "stop"; sequence: number }
  | { kind: "resume"; sequence: number };

export type LayoutMessage =
  | { kind: "frame"; positions: Float32Array; velocities: Float32Array; settled: boolean; sequence: number }
  | { kind: "error"; message: string };

export function createSimulation(input: LayoutInput, states?: LayoutNodeState[]): GraphSimulation {
  const ids = new Set(input.nodeIds);
  if (
    ids.size !== input.nodeIds.length ||
    input.edges.some((edge) => !ids.has(edge.source) || !ids.has(edge.target))
  ) {
    throw new Error("Graph contains duplicate nodes or missing edge endpoints");
  }
  const nodes: PhysicsNode[] = input.nodeIds.map((id, i) => ({
    id,
    radius: input.radii[i] ?? 15,
    ...states?.[i],
  }));

  const linkDist = input.linkDistance ?? 170;
  const chargeStr = input.chargeStrength ?? -760;
  const isDense = nodes.length > 100;

  return forceSimulation(nodes)
    .stop()
    .force(
      "link",
      forceLink<PhysicsNode, { source: string; target: string }>(input.edges.map((e) => ({ ...e })))
        .id((n) => n.id)
        .distance(linkDist)
        .strength(isDense ? 0.34 : 0.28),
    )
    .force("charge", forceManyBody().strength(chargeStr).distanceMax(isDense ? 520 : Infinity))
    .force("center", forceCenter(0, 0))
    .force(
      "collide",
      forceCollide<PhysicsNode>((n) => n.radius + (isDense ? 16 : 28)).strength(0.92),
    )
    .force("x", forceX(0).strength(isDense ? 0.045 : 0.032))
    .force("y", forceY(0).strength(isDense ? 0.045 : 0.032))
    .alphaDecay(isDense ? 0.05 : 0.04)
    .velocityDecay(0.36);
}

export function readPositions(simulation: GraphSimulation): Float32Array {
  const nodes = simulation.nodes();
  const positions = new Float32Array(nodes.length * 2);
  for (let i = 0; i < nodes.length; i += 1) {
    positions[i * 2] = nodes[i].x ?? 0;
    positions[i * 2 + 1] = nodes[i].y ?? 0;
  }
  return positions;
}

export function applyDrag(simulation: GraphSimulation, command: DragCommand): void {
  const node = simulation.nodes()[command.index];
  if (!node || !Number.isInteger(command.index) || !Number.isFinite(command.x) || !Number.isFinite(command.y)) {
    throw new Error("Invalid drag target");
  }
  node.x = command.x;
  node.y = command.y;
  node.vx = 0;
  node.vy = 0;
  node.fx = command.kind === "drag-end" ? null : command.x;
  node.fy = command.kind === "drag-end" ? null : command.y;
  if (command.kind !== "drag-move") {
    simulation.alpha(Math.max(simulation.alpha(), 0.18));
  }
  simulation.alphaTarget(command.kind === "drag-end" ? 0 : 0.08);
}
