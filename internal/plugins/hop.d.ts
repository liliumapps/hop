// Types for hop JavaScript commands (API version 1). Written by
// "hop init js"; hop keeps it up to date.

export type Where = "repo" | "folder" | "each" | "any";
export type Output = "status" | "terminal" | "silent";

/** What is selected when the command runs. */
export interface Context {
  screen: "list" | "changes" | "log" | "files" | "search";
  /** The repo the command targets. */
  repo?: string;
  /** The selected place (list) or the repo/dir (changes/files view). */
  path?: string;
  /** The opened or selected folder (workspace). */
  folder?: string;
  branch?: string;
  upstream?: string;
  ahead: number;
  behind: number;
  /** The repo's changed files. */
  files: { path: string; status: string; staged: boolean; untracked: boolean }[];
  /** The file and line under the diff cursor (changes view). */
  file?: string;
  line?: number;
  /** The selected history commit (changes view). */
  commit?: { hash: string; subject: string; author: string; when: string };
  /** Repos in the folder (where: "folder" or "each"). */
  repos?: string[];
}

export interface CommandSpec {
  name: string;
  /** Palette category; also what you can search by. Default "Custom". */
  category?: string;
  /** repo (default): needs a repo. folder/each: a workspace folder. any: always. */
  where?: Where;
  output?: Output;
  /** A key that runs it, e.g. "^t" (in the list, control keys only). */
  key?: string;
  /** Show the command only when this returns true (100 ms budget). */
  when?: (ctx: Context) => boolean | Promise<boolean>;
  /** Ask this question first. */
  confirm?: string | ((ctx: Context) => string);
  run: (ctx: Context, opts: { signal: AbortSignal }) => unknown | Promise<unknown>;
}

export interface ShResult {
  ok: boolean;
  out: string;
  err: string;
  code: number;
}

export interface ShOptions {
  /** Default: ctx.repo, else ctx.path. */
  cwd?: string;
  env?: Record<string, string>;
  /** Resolve with ok: false instead of throwing on failure. */
  allowFail?: boolean;
  timeout?: number;
  input?: string;
  signal?: AbortSignal;
}

export interface PickItem<T = unknown> {
  label: string;
  description?: string;
  value?: T;
}

export interface Hop {
  apiVersion: number;

  // Registering
  command(spec: CommandSpec): void;
  commands(defaults: Partial<CommandSpec>, list: CommandSpec[]): void;
  commands(list: CommandSpec[]): void;
  /** Commands made fresh each time the palette opens (100 ms budget). */
  provide(spec: Partial<CommandSpec> & { commands: (ctx: Context) => CommandSpec[] | Promise<CommandSpec[]> }): void;

  // hop's UI (inside run)
  /** A text prompt; null when cancelled. */
  ask(title: string, opts?: { initial?: string; hint?: string }): Promise<string | null>;
  confirm(question: string): Promise<boolean>;
  /** A fuzzy list; the chosen item's value, or null when cancelled. */
  pick<T = string>(title: string, items: (string | PickItem<T>)[]): Promise<T | null>;
  /** Text in the status line (also the result shown when the command ends). */
  notify(text: string, opts?: { error?: boolean }): Promise<void>;
  progress(done: number, total: number, label?: string): Promise<void>;
  open(urlOrPath: string): Promise<void>;
  edit(file: string, line?: number): Promise<void>;
  copy(text: string): Promise<void>;
  /** Leave hop and change the shell to dir. */
  cd(dir: string): Promise<void>;
  /** Re-read git state (default: the context's repo). */
  refresh(repo?: string): Promise<void>;
  /** Hand the terminal to an interactive program; resolves with its exit code. */
  terminal(cmd: string | string[], opts?: { cwd?: string }): Promise<{ code: number }>;

  // Helpers that run in Node
  sh(cmd: string | string[], opts?: ShOptions): Promise<ShResult>;
  git(args: string[], opts?: ShOptions): Promise<ShResult>;
  /** Run fn for each item in parallel, with progress in hop's status line. */
  each<T, R>(items: T[], fn: (item: T, i: number) => Promise<R>, opts?: { concurrency?: number; label?: string }): Promise<{ item: T; ok: boolean; value?: R; error?: string }[]>;
  status(repo?: string): Promise<{ branch: string; upstream: string; ahead: number; behind: number; files: Context["files"] }>;
  /** Quote a string for sh. */
  quote(s: string): string;
  path: typeof import("node:path");
}

declare global {
  const hop: Hop;
}
