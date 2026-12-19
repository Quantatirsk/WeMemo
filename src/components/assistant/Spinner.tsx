import "./agent.css";

/**
 * Ported from MetaAgent `LoadingIndicator.tsx`: 3x3 SpinKit Grid CSS spinner
 * inheriting `font-size` and `currentColor` from its container.
 */
export function Spinner({ className = "" }: { className?: string }) {
  return (
    <span className={`ma-spinner ${className}`.trim()} role="status" aria-label="加载中">
      <span className="ma-spinner-cube" />
      <span className="ma-spinner-cube" />
      <span className="ma-spinner-cube" />
      <span className="ma-spinner-cube" />
      <span className="ma-spinner-cube" />
      <span className="ma-spinner-cube" />
      <span className="ma-spinner-cube" />
      <span className="ma-spinner-cube" />
      <span className="ma-spinner-cube" />
    </span>
  );
}
