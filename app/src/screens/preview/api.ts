import { ApiError, call } from "@aiwb/core/api.ts";
import { pathOf } from "@aiwb/core/logic/keys.ts";
import type { ChatImage } from "@aiwb/core/types.ts";

export type PreviewScope = { chat: string; branch: string; sid?: string };
export type Size = { width: number; height: number };
export type DevicePreset = "desktop" | "tablet" | "phone";
export type PreviewDevice = Size & {
  dpr?: number; touch?: boolean; mobile?: boolean; orientation?: string; screenWidth?: number; screenHeight?: number;
};
export type BrowserState = {
  url?: string;
  title?: string;
  tab?: string;
  tabs?: { id: string; url: string; title: string }[];
  viewport?: Size;
  device?: PreviewDevice;
  engine?: string;
  version?: string;
  source?: string;
  mode?: "screenshot-only";
  reason?: string;
  navigationError?: { code: string; message: string };
};
export type PreviewConfig = {
  name: string; url?: string; cwd?: string; executable?: string; args?: string[]; envKeys?: string[]; attached?: boolean; error?: string;
};
export type BrowserPreview = {
  id: string;
  name?: string;
  url?: string;
  state: string;
  error?: string;
  browser?: BrowserState;
  controller?: "you" | "other" | "agent";
  attached?: boolean;
  pinned?: boolean;
  stopsIn?: number;
  sid?: string;
};
export type PreviewTool = { name: string; state: string; reason?: string; recovery?: string };
export type PreviewApproval = {
  id: string; kind?: "launch" | "origin"; description?: string; launch?: PreviewConfig; origin?: string; url?: string;
  sid?: string; branch?: string; adHoc?: boolean; loopback?: boolean; changed?: string[];
};
export type PreviewGrant = { project: string; kind: "launch" | "attach" | "origin"; key: string };
export type PreviewInventory = {
  configs?: PreviewConfig[];
  previews?: BrowserPreview[];
  tools?: PreviewTool[];
  runtime?: { state: string; reason?: string; recovery?: string };
  approvals?: PreviewApproval[];
  configError?: string;
};
export type PreviewFrame = BrowserState & { data: string; mimeType: string; browser?: BrowserState };
export type PreviewAction = { action: string; previewId?: string; [key: string]: unknown };
export type PreviewReply = Partial<BrowserPreview> & BrowserState & {
  image?: ChatImage;
  approvalId?: string;
  kind?: PreviewApproval["kind"];
  description?: string;
  launch?: PreviewConfig;
  origin?: string;
  logs?: string;
  entries?: { id: number; time: number; kind: string; tab?: string; url?: string; message?: string; level?: string; status?: number }[];
};

function endpoint(scope: PreviewScope, frameId?: string) {
  const { server, path } = pathOf("chats", scope.chat);
  const query = [`branch=${encodeURIComponent(scope.branch)}`];
  if (scope.sid) query.push(`sid=${encodeURIComponent(scope.sid)}`);
  if (frameId) query.push(`previewId=${encodeURIComponent(frameId)}`);
  return { server, path: `${path}/preview${frameId ? "/frame" : ""}?${query.join("&")}` };
}

export const previewAPI = {
  async list(scope: PreviewScope, signal?: AbortSignal) {
    const { server, path } = endpoint(scope);
    try {
      return await call<PreviewInventory>(server, "GET", path, undefined, false, signal);
    } catch (err) {
      if (err instanceof ApiError && (err.status === 501 || (err.status === 404 && (!err.said || err.message.toLowerCase() === "not found")))) {
        throw new Error("This server needs an update to open Browser Preview.");
      }
      throw err;
    }
  },
  action(scope: PreviewScope, action: PreviewAction, signal?: AbortSignal) {
    const { server, path } = endpoint(scope);
    return call<PreviewReply | undefined>(server, "POST", path, action, false, signal);
  },
  frame(scope: PreviewScope, previewId: string, signal: AbortSignal) {
    const { server, path } = endpoint(scope, previewId);
    return call<PreviewFrame | undefined>(server, "GET", path, undefined, false, signal);
  },
};
