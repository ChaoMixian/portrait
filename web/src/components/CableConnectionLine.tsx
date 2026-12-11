import { useNodes, useReactFlow, type ConnectionLineComponentProps } from "@xyflow/react";
import type { MachineFlowNode } from "./MachineFrameNode";
import { borderPoint, boxOf, containsPoint, type Box, type Point } from "./edgeGeometry";

function hoveredBox(
  boxes: Array<{ id: string; box: Box }>,
  fromId: string,
  pointer: Point,
): Box | null {
  return boxes.find((item) => item.id !== fromId && containsPoint(item.box, pointer, 10))?.box ?? null;
}

export default function CableConnectionLine({
  fromNode,
  toX,
  toY,
}: ConnectionLineComponentProps<MachineFlowNode>) {
  const nodes = useNodes();
  const { getInternalNode } = useReactFlow();
  const boxes = nodes.flatMap((node) => {
    const box = boxOf(getInternalNode(node.id));
    return box ? [{ id: node.id, box }] : [];
  });
  const fromBox = boxOf(fromNode);
  if (!fromBox) {
    return null;
  }
  const pointer = { x: toX, y: toY };
  const targetBox = hoveredBox(boxes, fromNode.id, pointer);
  const end = targetBox ? borderPoint(targetBox, fromBox.center, 4) : pointer;
  const start = borderPoint(fromBox, end, 4);
  const distance = Math.hypot(end.x - start.x, end.y - start.y);
  const sag = Math.min(70, distance * 0.18);
  const control = { x: (start.x + end.x) / 2, y: (start.y + end.y) / 2 + sag };
  const path = `M ${start.x} ${start.y} Q ${control.x} ${control.y} ${end.x} ${end.y}`;
  const angle = (Math.atan2(end.y - control.y, end.x - control.x) * 180) / Math.PI;
  const snapped = Boolean(targetBox);

  return (
    <g className={`cable-draft ${snapped ? "cable-draft-snapped" : ""}`}>
      <path className="cable-draft-sheath" d={path} />
      <path className="cable-draft-core" d={path} />
      <g transform={`translate(${end.x} ${end.y}) rotate(${angle})`}>
        <rect className="cable-draft-plug" height={8} rx={1.8} width={11} x={-9} y={-4} />
      </g>
      <circle className="cable-draft-origin" cx={start.x} cy={start.y} r={3.5} />
    </g>
  );
}
