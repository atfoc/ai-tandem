import type { AiwbPasteModule } from "./AiwbPaste.ts";

// The web box takes pasted images from the browser's paste event (ChipInput.web.tsx): no native module.
const none: AiwbPasteModule | null = null;
export default none;
