export default function BrandMark({ className = "size-6" }: { className?: string }) {
  return (
    <svg
      aria-hidden="true"
      className={className}
      fill="none"
      viewBox="2 2 60 60"
      xmlns="http://www.w3.org/2000/svg"
    >
      <path
        d="M56 32L44 11.215M44 11.215L20 11.215M20 11.215L8 32M8 32L20 52.785M20 52.785L44 52.785M44 52.785L56 32M56 32L20 11.215M20 11.215L20 52.785M20 52.785L56 32M44 11.215L8 32M8 32L44 52.785M44 52.785L44 11.215"
        fill="none"
        stroke="#8A8A92"
        strokeLinecap="round"
        strokeWidth="1.7"
      />
      <circle cx="56" cy="32" r="3.4" fill="currentColor" />
      <circle cx="44" cy="11.215" r="3.4" fill="currentColor" />
      <circle cx="20" cy="11.215" r="3.4" fill="currentColor" />
      <circle cx="8" cy="32" r="3.4" fill="currentColor" />
      <circle cx="20" cy="52.785" r="3.4" fill="currentColor" />
      <circle cx="44" cy="52.785" r="3.4" fill="currentColor" />
    </svg>
  );
}
