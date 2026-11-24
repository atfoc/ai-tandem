import type { Size } from "./api.ts";
import type { BrowserInput } from "./interaction.ts";

export type PreviewSurfaceProps = {
  src: string;
  title: string;
  displayed: Size;
  viewport: Size;
  touch: boolean;
  interactive: boolean;
  send(input: BrowserInput): void;
};
