import type { SVGProps } from "react";
import type { Theme } from "../kit";

export type AxpaceMarkProps = Omit<SVGProps<SVGSVGElement>, "children"> & {
  size?: number;
  /** "shaded" uses the 3D shaded isometric cube (uploaded light/dark marks);
   *  "line" uses the pure geometric wireframe mark (crisp at <= 18px). */
  variant?: "shaded" | "line";
  /** Optional explicit theme override (e.g. inside Stageshow stages). */
  theme?: Theme;
};

export function AxpaceMark({
  size = 22,
  variant = "shaded",
  theme,
  className,
  ...rest
}: AxpaceMarkProps) {
  const height = Math.round((size * 870) / 990);
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={height}
      viewBox="165 148 990 870"
      aria-hidden="true"
      className={className ? `ax-mark ${className}` : "ax-mark"}
      data-mark-theme={theme}
      {...rest}
    >
      {variant === "shaded" && (
        <>
          <path className="ax-mark-top" d="M660 519 832 620 660 721 488 620Z" />
          <path className="ax-mark-right" d="M832 620V822L660 923V721Z" />
          <path className="ax-mark-lu" d="M488 620 660 721 488 822Z" />
          <path className="ax-mark-ll" d="M488 822 660 721V923Z" />
        </>
      )}
      <g fill="none" stroke="currentColor">
        <path strokeWidth="26" d="M660 188 1120.148 985H199.852Z" />
        <path strokeWidth="26" d="M660 188V519M199.852 985 488 822M1120.148 985 832 822" />
        <path
          strokeWidth="22"
          strokeLinejoin="round"
          d="M660 519 832 620V822L660 923 488 822V620Z M488 620 832 822 M832 620 488 822"
        />
      </g>
    </svg>
  );
}
