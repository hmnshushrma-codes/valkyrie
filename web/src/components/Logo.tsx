import { useId } from "react";

/**
 * Placeholder Valkyrie mark: a shield with two wing strokes. Original
 * artwork; replace when real branding exists. `fill` (0..1) fills it from
 * the bottom, used by the splash screen as checks pass.
 */
export function Logo({ fill = 1, size = 96, title = "Valkyrie" }: { fill?: number; size?: number; title?: string }) {
  const id = useId();
  const clip = `${id}-clip`;
  const h = 100 * Math.max(0, Math.min(1, fill));
  const shape = "M50 6 L86 20 L82 58 C78 78 64 90 50 96 C36 90 22 78 18 58 L14 20 Z";
  return (
    <svg
      className="logo"
      width={size}
      height={size}
      viewBox="0 0 100 100"
      {...(title ? { role: "img", "aria-label": title } : { "aria-hidden": true })}
    >
      <defs>
        <clipPath id={clip}>
          <rect className="logo-fill-rect" x="0" y={100 - h} width="100" height={h} />
        </clipPath>
      </defs>
      <path d={shape} className="logo-outline" />
      <path d={shape} className="logo-fill" clipPath={`url(#${clip})`} />
      <path d="M50 30 C40 36 30 38 22 36 C30 46 40 48 50 44 C60 48 70 46 78 36 C70 38 60 36 50 30 Z" className="logo-wings" />
      <path d="M50 44 L50 80" className="logo-blade" />
    </svg>
  );
}
