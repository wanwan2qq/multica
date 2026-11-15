// @vitest-environment node

import { describe, expect, it, vi } from "vitest";

// Path derivation only; `app` is consulted by the packaged-app guards, which
// these cases never reach. Upstream's electron guard requires the mock.
vi.mock("electron", () => ({
  app: { isPackaged: false, getPath: () => "/tmp/multica-updater-test" },
}));
import {
  darwinInstalledAppBundlePath,
  darwinUpdateZipPath,
  darwinUpdaterCacheDir,
} from "./updater-install-darwin";

describe("darwin post-quit install paths", () => {
  it("derives the electron-updater cache and zip location", () => {
    expect(darwinUpdaterCacheDir("/Users/me")).toBe(
      "/Users/me/Library/Caches/@multicadesktop-updater",
    );
    expect(darwinUpdateZipPath("/Users/me/nonexistent")).toBeNull();
  });

  it("derives the installed .app bundle from the executable path", () => {
    expect(
      darwinInstalledAppBundlePath(
        "/Applications/Multica.app/Contents/MacOS/Multica",
      ),
    ).toBe("/Applications/Multica.app");
  });
});
