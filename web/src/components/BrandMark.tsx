export default function BrandMark({ className = "size-6" }: { className?: string }) {
  return (
    <svg
      aria-hidden="true"
      className={className}
      fill="none"
      viewBox="0 0 64 64"
      xmlns="http://www.w3.org/2000/svg"
    >
      <path
        d="M54 32 43 12.947 21 12.947 10 32 21 51.053 43 51.053Z"
        fill="#2A3B51"
        stroke="#2A3B51"
        strokeWidth="9"
        strokeLinejoin="round"
      />
      <g stroke="#A8B7C9" strokeLinecap="round" strokeLinejoin="round" strokeWidth="2.2">
        <path d="M54 32 43 12.947 21 12.947 10 32 21 51.053 43 51.053Z" />
        <path
          d="M21 12.947 54 32 21 51.053Z"
          transform="translate(32 32) scale(0.94) translate(-32 -32)"
        />
      </g>
      <g fill="#FFFFFF">
        <circle cx="54" cy="32" r="3.4" />
        <circle cx="43" cy="12.947" r="3.4" />
        <circle cx="21" cy="12.947" r="3.4" />
        <circle cx="10" cy="32" r="3.4" />
        <circle cx="21" cy="51.053" r="3.4" />
        <circle cx="43" cy="51.053" r="3.4" />
      </g>
    </svg>
  );
}
