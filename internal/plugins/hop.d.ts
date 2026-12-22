// Types for hop JavaScript commands (API version 1). Written by
// "hop init js"; hop keeps it up to date.

export type Screen = "list" | "changes" | "log" | "files" | "search";
export type Target = "repo" | "folder" | "each" | "any";
export type EventName = "repo.opened" | "repo.fetched" | "repo.removed" | "command.done";

/** What is selected when the command runs. */
export interface Context {
  screen: Screen;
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
  /** Repos in the folder (target: "folder"). */
  repos?: string[];
}

/** Conditions; all of them must match. */
export interface When {
  /** Repo name or path globs (** works). */
  repos?: string | string[];
  /** File globs; one existing match is enough. */
  files?: string | string[];
  branch?: string | string[];
  dirty?: boolean;
}

/** The same fields as [[command]] in config.toml. */
export interface CommandSpec {
  name: string;
  /** For [keys], [actions], and hop.run. Default "js.<file>.<name>". */
  id?: string;
  /** Palette category; also what you can search by. Default "Custom". */
  category?: string;
  /** Screens that offer it. Default: all. */
  on?: Screen | Screen[];
  /** repo (default): needs a repo. folder: once for the opened folder.
   * each: run() is called for every repo of that folder. any: always. */
  target?: Target;
  output?: "status" | "silent";
  /** A key that runs it, e.g. "^t" (in the list: ^, alt+, and function keys). */
  key?: string;
  /** Conditions, or a function (100 ms budget). */
  when?: When | ((ctx: Context) => boolean | Promise<boolean>);
  /** List it first in the palette. */
  suggest?: boolean | ((ctx: Context) => boolean);
  /** Ask this question first. */
  confirm?: string | ((ctx: Context) => string);
  run: (ctx: Context, opts: { signal: AbortSignal }) => unknown | Promise<unknown>;
}

export interface HopEvent {
  name: EventName;
  /** The repo it is about ("" when a command ran without one). */
  repo: string;
  /** repo.fetched: new commits on the upstream. */
  newCommits: number;
  /** command.done: the command's id and whether it worked. */
  command?: string;
  ok: boolean;
  context: Context;
}

export interface Place {
  path: string;
  name: string;
  kind: "repo" | "group" | "unit";
  parent?: string;
  pinned: boolean;
  /** Known once hop has read the repo. */
  branch?: string;
  changed?: number;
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

  /** Run fn when something happens. What it starts causes no more events. */
  on(event: EventName, fn: (event: HopEvent, opts: { signal: AbortSignal }) => unknown | Promise<unknown>): void;

  // hop itself (inside run)
  /** Start any action by id ("hop actions" lists them). It asks its own
   * questions. Resolves once started; throws when it does not apply here. */
  run(id: string): Promise<void>;
  /** Every place hop knows. */
  places(): Promise<Place[]>;
  /** Scan for repos; resolves with the number of places when done. */
  rescan(): Promise<number>;
  /** Ask, then move a repo or folder from Places to the Trash. False when
   * the answer is no. */
  trash(path: string): Promise<boolean>;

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
