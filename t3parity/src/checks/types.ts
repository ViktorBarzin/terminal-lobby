import type { BrowserContext } from 'playwright';
import type { Binding } from '../generate.ts';
import type { Observation } from '../results.ts';
import type { Surface, SurfaceKind } from '../surface.ts';

export type Ctx = {
  t3Host: string;
  lobbyOrigin: string;
  environmentId: string;
  thread: { environmentId: string; threadId: string } | null;
  bindings: Binding[];
  context: BrowserContext;
  /** One value per run; the storage check writes it natively and reads it in the pane. */
  nonce: string;
  /** Opens a throwaway surface on a new page, for checks that navigate the top window. */
  openSurface: (kind: SurfaceKind, path: string) => Promise<Surface>;
};

export type Check = {
  /** Archives, deletes, settles or otherwise changes T3 state; runs only with --allow-mutations. */
  mutates: boolean;
  run(s: Surface, ctx: Ctx): Promise<Observation>;
};
