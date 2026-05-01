import { ChildProcessWithoutNullStreams, spawn } from "node:child_process";
import net from "node:net";
import path from "node:path";

const STARTUP_TIMEOUT_MS = 20_000;

async function findFreePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      if (!address || typeof address === "string") {
        reject(new Error("failed to allocate sidecar port"));
        return;
      }
      resolve(address.port);
      server.close();
    });
  });
}

async function waitForHealth(port: number): Promise<void> {
  const start = Date.now();
  while (Date.now() - start < STARTUP_TIMEOUT_MS) {
    try {
      const res = await fetch(`http://127.0.0.1:${port}/health`);
      if (res.ok) {
        return;
      }
    } catch {
      // retry until timeout
    }
    await new Promise((r) => setTimeout(r, 300));
  }
  throw new Error("sidecar health check timeout");
}

export class SidecarManager {
  private process?: ChildProcessWithoutNullStreams;
  private port?: number;

  get baseUrl(): string {
    if (!this.port) {
      throw new Error("sidecar not started");
    }
    return `http://127.0.0.1:${this.port}`;
  }

  async start(): Promise<void> {
    if (this.process && this.port) return;

    this.port = await findFreePort();
    const env = { ...process.env, AGENTDECK_PORT: String(this.port) };
    const sidecarBin = process.env.AGENTDECK_SIDECAR_BIN;

    if (sidecarBin) {
      this.process = spawn(sidecarBin, [], {
        env,
        stdio: "pipe",
        windowsHide: true
      });
    } else {
      const repoRoot = path.resolve(__dirname, "..");
      const sidecarRoot = path.join(repoRoot, "sidecar");
      this.process = spawn(
        "go",
        ["run", "./cmd/agentdeckd", "-port", String(this.port)],
        {
          cwd: sidecarRoot,
          env,
          stdio: "pipe",
          windowsHide: true
        }
      );
    }

    this.process.stdout.on("data", (d) => {
      process.stdout.write(`[sidecar] ${d}`);
    });
    this.process.stderr.on("data", (d) => {
      process.stderr.write(`[sidecar] ${d}`);
    });
    this.process.on("exit", (code) => {
      if (code !== 0) {
        process.stderr.write(`[sidecar] exited with code ${code}\n`);
      }
      this.process = undefined;
      this.port = undefined;
    });

    await waitForHealth(this.port);
  }

  stop(): void {
    this.process?.kill();
    this.process = undefined;
    this.port = undefined;
  }
}
