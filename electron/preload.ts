import { contextBridge, ipcRenderer } from "electron";
import { IpcChannel } from "./channels";

type Payload = {
  pathParams?: Record<string, string>;
  query?: Record<string, string | number | boolean | undefined>;
  body?: unknown;
};

contextBridge.exposeInMainWorld("agentDeck", {
  invoke: (channel: IpcChannel, payload?: Payload) =>
    ipcRenderer.invoke(channel, payload),
  pickDirectory: (defaultPath?: string) =>
    ipcRenderer.invoke("dialog.pickDirectory", { defaultPath }),
  pickFiles: () => ipcRenderer.invoke("dialog.pickFiles"),
  pickImages: () => ipcRenderer.invoke("dialog.pickImages"),
  saveImageDataUrl: (dataUrl: string) =>
    ipcRenderer.invoke("attachments.saveImageDataUrl", { dataUrl }),
  openProjectDirectory: (workspacePath: string) =>
    ipcRenderer.invoke("project.openDirectory", { workspacePath }),
  openProjectInVSCode: (workspacePath: string) =>
    ipcRenderer.invoke("project.openInVSCode", { workspacePath })
});
