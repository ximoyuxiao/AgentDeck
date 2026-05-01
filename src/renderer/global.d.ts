import type { IpcChannel } from "../../electron/channels";

declare global {
  interface Window {
    agentDeck: {
      invoke: (
        channel: IpcChannel,
        payload?: {
          pathParams?: Record<string, string>;
          query?: Record<string, string | number | boolean | undefined>;
          body?: unknown;
        }
      ) => Promise<unknown>;
      pickDirectory: (defaultPath?: string) => Promise<string | null>;
      pickFiles: () => Promise<string[]>;
      pickImages: () => Promise<string[]>;
      saveImageDataUrl: (dataUrl: string) => Promise<{ path: string }>;
      openProjectDirectory: (workspacePath: string) => Promise<{ ok: true }>;
      openProjectInVSCode: (workspacePath: string) => Promise<{ ok: true }>;
    };
  }
}

export {};
