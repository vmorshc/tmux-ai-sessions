/**
 * ccs Pi extension.
 *
 * Copy to ~/.pi/agent/extensions/ccs.ts, then restart Pi or run /reload.
 * The extension shells out to `ccs hook <status>` and sends a JSON payload on stdin.
 */

import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { spawn } from "node:child_process";

type CcsStatus = "working" | "idle" | "ended";

type CcsPayload = {
	agent: "pi";
	session_id: string;
	transcript_path: string;
	cwd: string;
	source: string;
	model: string;
	prompt?: string;
};

function modelName(ctx: ExtensionContext): string {
	const model = ctx.model;
	if (!model) return "";
	const record = model as { provider?: unknown; id?: unknown };
	const provider = typeof record.provider === "string" ? record.provider : "";
	const id = typeof record.id === "string" ? record.id : "";
	if (provider && id) return `${provider}/${id}`;
	return id || provider;
}

function buildPayload(ctx: ExtensionContext, source: string, prompt?: string): CcsPayload {
	const sessionFile = ctx.sessionManager.getSessionFile();
	const payload: CcsPayload = {
		agent: "pi",
		session_id: ctx.sessionManager.getSessionId(),
		transcript_path: sessionFile === undefined ? "" : sessionFile,
		cwd: ctx.cwd,
		source,
		model: modelName(ctx),
	};
	if (prompt && prompt.trim() !== "") {
		payload.prompt = prompt;
	}
	return payload;
}

function sendCcs(status: CcsStatus, payload: CcsPayload): Promise<void> {
	return new Promise((resolve) => {
		let settled = false;
		const finish = () => {
			if (settled) return;
			settled = true;
			resolve();
		};

		const child = spawn("ccs", ["hook", status], {
			stdio: ["pipe", "ignore", "ignore"],
		});

		child.once("error", finish);
		child.once("close", finish);
		child.stdin?.once("error", () => undefined);
		child.stdin?.end(JSON.stringify(payload));
	});
}

export default function (pi: ExtensionAPI) {
	pi.on("before_agent_start", async (event, ctx) => {
		await sendCcs("working", buildPayload(ctx, "before_agent_start", event.prompt));
	});

	pi.on("agent_end", async (_event, ctx) => {
		await sendCcs("idle", buildPayload(ctx, "agent_end"));
	});

	pi.on("session_shutdown", async (event, ctx) => {
		if (event.reason === "reload") return;
		await sendCcs("ended", buildPayload(ctx, `session_shutdown:${event.reason}`));
	});
}
