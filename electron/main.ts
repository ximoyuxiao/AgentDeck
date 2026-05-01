import path from "node:path";
import { spawn } from "node:child_process";
import { mkdir, stat, writeFile } from "node:fs/promises";
import { app, BrowserWindow, dialog, ipcMain, Menu, shell, type OpenDialogOptions } from "electron";
import { IPC_CHANNELS, IpcChannel } from "./channels";
import { SidecarManager } from "./sidecar";

const sidecar = new SidecarManager();

type InvokePayload = {
  pathParams?: Record<string, string>;
  query?: Record<string, string | number | boolean | undefined>;
  body?: unknown;
};

function toWorkspacePath(input?: string): string {
  const trimmed = input?.trim() ?? "";
  if (!trimmed) {
    throw new Error("workspacePath is required");
  }
  return path.resolve(trimmed);
}

async function validateWorkspaceDirectory(input?: string): Promise<string> {
  const workspacePath = toWorkspacePath(input);
  let info;
  try {
    info = await stat(workspacePath);
  } catch (err) {
    const candidate = err as { code?: string };
    if (candidate?.code === "ENOENT") {
      throw new Error(`WORKSPACE_PATH_NOT_FOUND:${workspacePath}`);
    }
    throw err;
  }
  if (!info.isDirectory()) {
    throw new Error("workspacePath must be a directory");
  }
  return workspacePath;
}

function launchCommand(command: string, args: string[]): Promise<void> {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, {
      detached: true,
      stdio: "ignore",
      windowsHide: true
    });
    child.once("error", reject);
    child.once("spawn", () => {
      child.unref();
      resolve();
    });
  });
}

async function openWorkspaceInVSCode(workspacePath: string): Promise<void> {
  const commands = process.platform === "win32"
    ? ["code.cmd", "code.exe", "code"]
    : ["code"];

  let launchError: unknown = null;
  for (const command of commands) {
    try {
      await launchCommand(command, [workspacePath]);
      return;
    } catch (err) {
      launchError = err;
    }
  }

  const normalized = workspacePath.replace(/\\/g, "/");
  const vscodeUri = `vscode://file/${encodeURI(normalized)}`;
  try {
    await shell.openExternal(vscodeUri);
    return;
  } catch (err) {
    if (!launchError) {
      launchError = err;
    }
  }

  throw new Error(
    `无法使用 VSCode 打开目录，请确认已安装 VSCode 并配置 code 命令。${launchError ? ` ${String(launchError)}` : ""}`
  );
}

function buildUrl(
  base: string,
  templatePath: string,
  payload?: InvokePayload
): string {
  const filledPath = templatePath.replace(/:([A-Za-z0-9_]+)/g, (_, key) => {
    const value = payload?.pathParams?.[key];
    if (!value) {
      throw new Error(`missing path parameter: ${key}`);
    }
    return encodeURIComponent(value);
  });
  const url = new URL(`${base}${filledPath}`);
  if (payload?.query) {
    for (const [k, v] of Object.entries(payload.query)) {
      if (v !== undefined) {
        url.searchParams.set(k, String(v));
      }
    }
  }
  return url.toString();
}

async function invokeChannel(channel: IpcChannel, payload?: InvokePayload) {
  const route = IPC_CHANNELS[channel];
  const url = buildUrl(sidecar.baseUrl, route.path, payload);
  const res = await fetch(url, {
    method: route.method,
    headers: { "content-type": "application/json" },
    body: route.method === "GET" || route.method === "DELETE"
      ? undefined
      : JSON.stringify(payload?.body ?? {})
  });
  const text = await res.text();
  const parsed = text ? JSON.parse(text) : null;
  if (!res.ok) {
    throw new Error(parsed?.error ?? `request failed: ${res.status}`);
  }
  return parsed;
}

function extensionByMime(mimeType: string): string {
  switch (mimeType.toLowerCase()) {
    case "image/png":
      return "png";
    case "image/jpeg":
    case "image/jpg":
      return "jpg";
    case "image/gif":
      return "gif";
    case "image/webp":
      return "webp";
    case "image/bmp":
      return "bmp";
    default:
      return "";
  }
}

async function saveImageDataUrlToFile(dataUrl: string): Promise<string> {
  const match = /^data:(image\/[a-zA-Z0-9.+-]+);base64,([A-Za-z0-9+/=]+)$/.exec(dataUrl.trim());
  if (!match) {
    throw new Error("invalid image data");
  }
  const mimeType = match[1];
  const base64 = match[2];
  const ext = extensionByMime(mimeType);
  if (!ext) {
    throw new Error(`unsupported image mime type: ${mimeType}`);
  }

  const outputDir = path.join(app.getPath("userData"), "attachments");
  await mkdir(outputDir, { recursive: true });
  const fileName = `paste-${Date.now()}-${Math.random().toString(36).slice(2, 8)}.${ext}`;
  const targetPath = path.join(outputDir, fileName);
  await writeFile(targetPath, Buffer.from(base64, "base64"));
  return targetPath;
}

async function pickFilesDialog(): Promise<string[]> {
  const activeWindow = BrowserWindow.getFocusedWindow();
  const options: OpenDialogOptions = {
    title: "上传文件",
    properties: ["openFile", "multiSelections"],
    filters: [
      { name: "Image Files", extensions: ["png", "jpg", "jpeg", "gif", "webp", "bmp"] },
      { name: "All Files", extensions: ["*"] }
    ]
  };
  const result = activeWindow
    ? await dialog.showOpenDialog(activeWindow, options)
    : await dialog.showOpenDialog(options);
  if (result.canceled || result.filePaths.length === 0) {
    return [];
  }
  return result.filePaths;
}

async function createWindow() {
  const win = new BrowserWindow({
    width: 1420,
    height: 920,
    autoHideMenuBar: true,
    webPreferences: {
      preload: path.join(__dirname, "preload.js"),
      contextIsolation: true,
      nodeIntegration: false
    }
  });

  const devServer = process.env.VITE_DEV_SERVER_URL;
  if (devServer) {
    await win.loadURL(devServer);
    if (process.env.AGENTDECK_OPEN_DEVTOOLS === "1") {
      win.webContents.openDevTools({ mode: "detach" });
    }
  } else {
    await win.loadFile(path.join(__dirname, "..", "dist-renderer", "index.html"));
  }

  win.setMenuBarVisibility(false);
}

app.whenReady().then(async () => {
  if (process.platform !== "darwin") {
    Menu.setApplicationMenu(null);
  }

  await sidecar.start();

  for (const channel of Object.keys(IPC_CHANNELS) as IpcChannel[]) {
    ipcMain.handle(channel, (_event, payload?: InvokePayload) =>
      invokeChannel(channel, payload)
    );
  }
  ipcMain.handle(
    "dialog.pickDirectory",
    async (_event, payload?: { defaultPath?: string }) => {
      const activeWindow = BrowserWindow.getFocusedWindow();
      const options: OpenDialogOptions = {
        title: "选择项目目录",
        properties: ["openDirectory", "createDirectory"],
        defaultPath: payload?.defaultPath?.trim() || undefined
      };
      const result = activeWindow
        ? await dialog.showOpenDialog(activeWindow, options)
        : await dialog.showOpenDialog(options);
      if (result.canceled || result.filePaths.length === 0) {
        return null;
      }
      return result.filePaths[0];
    }
  );
  ipcMain.handle("dialog.pickFiles", async () => pickFilesDialog());
  ipcMain.handle("dialog.pickImages", async () => pickFilesDialog());
  ipcMain.handle("attachments.saveImageDataUrl", async (_event, payload?: { dataUrl?: string }) => {
    const dataUrl = payload?.dataUrl?.trim() ?? "";
    if (!dataUrl) {
      throw new Error("dataUrl is required");
    }
    const savedPath = await saveImageDataUrlToFile(dataUrl);
    return { path: savedPath };
  });
  ipcMain.handle(
    "project.openDirectory",
    async (_event, payload?: { workspacePath?: string }) => {
      const workspacePath = await validateWorkspaceDirectory(payload?.workspacePath);
      const error = await shell.openPath(workspacePath);
      if (error) {
        throw new Error(error);
      }
      return { ok: true };
    }
  );
  ipcMain.handle(
    "project.openInVSCode",
    async (_event, payload?: { workspacePath?: string }) => {
      const workspacePath = await validateWorkspaceDirectory(payload?.workspacePath);
      await openWorkspaceInVSCode(workspacePath);
      return { ok: true };
    }
  );

  await createWindow();
});

app.on("before-quit", () => {
  sidecar.stop();
});

app.on("window-all-closed", () => {
  if (process.platform !== "darwin") {
    app.quit();
  }
});
