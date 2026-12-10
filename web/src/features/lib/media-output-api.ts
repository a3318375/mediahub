export type OutputKind = "strm" | "quark-strm" | "scraping";

export type OutputConfigKind = OutputKind | "strm-shared" | "organize-shared";

export type Drive = "115" | "quark";

export type OutputConfig = {drives?: Drive[]; sourceId: string; outputDir: string; baseUrl: string; cron: string};

export type OutputStatus = {state: string; startedAt: string; finishedAt: string; scanned: number; completed: number; skipped: number; failed: number; error?: string; issues: string[]};

export type OutputJob = {config: OutputConfig; status: OutputStatus; configured: boolean};
