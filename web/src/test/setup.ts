import "@testing-library/jest-dom/vitest";
import { afterEach } from "vitest";
import { cleanup } from "@testing-library/react";
import { voiceSettings } from "../voice/settings";

afterEach(() => {
  cleanup();
  sessionStorage.clear();
  localStorage.clear();
  voiceSettings.reload();
});

// jsdom lacks <dialog> methods.
if (!HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute("open", "");
  };
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute("open");
  };
}
