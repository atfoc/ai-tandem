import { requireOptionalNativeModule } from "expo";

import type { AiwbPasteModule } from "./AiwbPaste.ts";

// The native module (ios/AiwbPasteModule.swift, android/.../AiwbPasteModule.kt). Its contract is AiwbPaste.ts. Null in a build that was
// made before the module existed: the box then takes images through the picker only, as before.
export default requireOptionalNativeModule<AiwbPasteModule>("AiwbPaste");
