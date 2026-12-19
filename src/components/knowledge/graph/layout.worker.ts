import { applyDrag, createSimulation, readPositions, type GraphSimulation, type LayoutCommand, type LayoutMessage } from "./layout";

let simulation: GraphSimulation | undefined;
let sequence = 0;

function publish(settled: boolean) {
  if (!simulation) return;
  const positions = readPositions(simulation);
  const nodes = simulation.nodes();
  const velocities = new Float32Array(positions.length);
  for (let i = 0; i < nodes.length; i += 1) {
    velocities[i * 2] = nodes[i].vx ?? 0;
    velocities[i * 2 + 1] = nodes[i].vy ?? 0;
  }
  const message: LayoutMessage = { kind: "frame", positions, velocities, settled, sequence };
  (self as unknown as Worker).postMessage(message, [positions.buffer, velocities.buffer]);
}

self.onmessage = (event: MessageEvent<LayoutCommand>) => {
  try {
    const command = event.data;
    if (command.kind === "initialize") {
      simulation?.stop();
      sequence = 0;
      simulation = createSimulation(command.input, command.states);
      const warmTicks = command.prewarmTicks ?? 85;
      for (let i = 0; i < warmTicks; i += 1) {
        simulation.tick();
      }
      simulation.on("tick", () => publish(false)).on("end", () => publish(true));
      if (command.mode === "animate") {
        simulation.alpha(0.16);
        publish(false);
        simulation.restart();
      } else {
        simulation.alpha(0);
        publish(true);
      }
      return;
    }
    if (!simulation) throw new Error("Layout has not been initialized");
    if (command.sequence <= sequence) return;
    sequence = command.sequence;
    if (command.kind === "stop") {
      simulation.stop();
      publish(true);
      return;
    }
    if (command.kind === "resume") {
      simulation.alpha(0.2).restart();
      return;
    }
    applyDrag(simulation, command);
    simulation.restart();
  } catch (error) {
    simulation?.stop();
    const message: LayoutMessage = {
      kind: "error",
      message: error instanceof Error ? error.message : "Layout failed",
    };
    (self as unknown as Worker).postMessage(message);
  }
};
