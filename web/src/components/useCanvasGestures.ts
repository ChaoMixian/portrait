import { useReactFlow } from "@xyflow/react";
import { useEffect, useRef, type RefObject } from "react";

const MIN_ZOOM = 0.2;
const MAX_ZOOM = 1.35;
const WHEEL_ZOOM_SENSITIVITY = 0.012;
const ZOOM_SMOOTHING = 0.3;
const LINE_HEIGHT = 16;

type WebKitGestureEvent = Event & {
  scale: number;
  clientX: number;
  clientY: number;
};

function isOverPane(target: EventTarget | null) {
  return target instanceof Element && Boolean(target.closest(".react-flow__pane"));
}

function clampZoom(value: number) {
  return Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, value));
}

export function useCanvasGestures(
  containerRef: RefObject<HTMLElement | null>,
  onUserViewport?: () => void,
) {
  const { getViewport, setViewport } = useReactFlow();
  const onUserViewportRef = useRef(onUserViewport);
  onUserViewportRef.current = onUserViewport;

  useEffect(() => {
    const container = containerRef.current;
    if (!container) {
      return;
    }

    let frame = 0;
    let targetZoom: number | null = null;
    let anchor = { x: 0, y: 0 };
    let flowPoint = { x: 0, y: 0 };
    let gestureActive = false;
    let gestureBaseZoom = 1;
    let gestureAnchor = { x: 0, y: 0 };
    let gestureFlowPoint = { x: 0, y: 0 };

    const step = () => {
      frame = 0;
      if (targetZoom === null) {
        return;
      }
      const current = getViewport().zoom;
      const next = Math.abs(targetZoom - current) < 0.0005 ? targetZoom : current + (targetZoom - current) * ZOOM_SMOOTHING;
      setViewport({
        x: anchor.x - flowPoint.x * next,
        y: anchor.y - flowPoint.y * next,
        zoom: next,
      });
      if (Math.abs(targetZoom - next) < 0.0005) {
        targetZoom = null;
        return;
      }
      frame = window.requestAnimationFrame(step);
    };

    const setZoomTarget = (zoom: number, x: number, y: number, baseFlowPoint?: { x: number; y: number }) => {
      const viewport = getViewport();
      anchor = { x, y };
      flowPoint = baseFlowPoint ?? {
        x: (x - viewport.x) / viewport.zoom,
        y: (y - viewport.y) / viewport.zoom,
      };
      targetZoom = clampZoom(zoom);
      if (!frame) {
        frame = window.requestAnimationFrame(step);
      }
    };

    const anchorFromEvent = (event: { clientX: number; clientY: number }) => {
      const rect = container.getBoundingClientRect();
      const x = event.clientX - rect.left;
      const y = event.clientY - rect.top;
      const viewport = getViewport();
      return {
        anchor: { x, y },
        flowPoint: {
          x: (x - viewport.x) / viewport.zoom,
          y: (y - viewport.y) / viewport.zoom,
        },
      };
    };

    const onWheel = (event: WheelEvent) => {
      if (!isOverPane(event.target)) {
        return;
      }
      if (event.target instanceof Element && event.target.closest(".nowheel")) {
        return;
      }
      event.preventDefault();
      event.stopImmediatePropagation();
      if (gestureActive) {
        return;
      }
      onUserViewportRef.current?.();

      const unitX = event.deltaMode === 1 ? LINE_HEIGHT : event.deltaMode === 2 ? container.clientWidth : 1;
      const unitY = event.deltaMode === 1 ? LINE_HEIGHT : event.deltaMode === 2 ? container.clientHeight : 1;

      if (!event.ctrlKey && !event.metaKey) {
        let deltaX = event.deltaX * unitX;
        let deltaY = event.deltaY * unitY;
        if (event.shiftKey && !deltaX) {
          deltaX = deltaY;
          deltaY = 0;
        }
        if (!deltaX && !deltaY) {
          return;
        }
        if (targetZoom !== null) {
          anchor = { x: anchor.x - deltaX, y: anchor.y - deltaY };
        }
        const viewport = getViewport();
        setViewport({
          x: viewport.x - deltaX,
          y: viewport.y - deltaY,
          zoom: viewport.zoom,
        });
        return;
      }

      const delta = Math.max(-40, Math.min(40, event.deltaY * unitY));
      const point = anchorFromEvent(event);
      const baseZoom = targetZoom ?? getViewport().zoom;
      setZoomTarget(baseZoom * Math.exp(-delta * WHEEL_ZOOM_SENSITIVITY), point.anchor.x, point.anchor.y, point.flowPoint);
    };

    const onGestureStart = (raw: Event) => {
      const event = raw as WebKitGestureEvent;
      const target = event.target instanceof Element ? event.target : document.elementFromPoint(event.clientX, event.clientY);
      if (!isOverPane(target)) {
        return;
      }
      event.preventDefault();
      event.stopImmediatePropagation();
      gestureActive = true;
      onUserViewportRef.current?.();
      const point = anchorFromEvent(event);
      gestureBaseZoom = getViewport().zoom;
      gestureAnchor = point.anchor;
      gestureFlowPoint = point.flowPoint;
      targetZoom = gestureBaseZoom;
    };

    const onGestureChange = (raw: Event) => {
      if (!gestureActive) {
        return;
      }
      const event = raw as WebKitGestureEvent;
      event.preventDefault();
      event.stopImmediatePropagation();
      setZoomTarget(gestureBaseZoom * event.scale, gestureAnchor.x, gestureAnchor.y, gestureFlowPoint);
    };

    const onGestureEnd = (raw: Event) => {
      if (!gestureActive) {
        return;
      }
      const event = raw as WebKitGestureEvent;
      event.preventDefault();
      event.stopImmediatePropagation();
      gestureActive = false;
    };

    container.addEventListener("wheel", onWheel, { capture: true, passive: false });
    container.addEventListener("gesturestart", onGestureStart, { capture: true, passive: false });
    container.addEventListener("gesturechange", onGestureChange, { capture: true, passive: false });
    container.addEventListener("gestureend", onGestureEnd, { capture: true, passive: false });

    return () => {
      container.removeEventListener("wheel", onWheel, { capture: true });
      container.removeEventListener("gesturestart", onGestureStart, { capture: true });
      container.removeEventListener("gesturechange", onGestureChange, { capture: true });
      container.removeEventListener("gestureend", onGestureEnd, { capture: true });
      if (frame) {
        window.cancelAnimationFrame(frame);
      }
    };
  }, [containerRef, getViewport, setViewport]);
}
