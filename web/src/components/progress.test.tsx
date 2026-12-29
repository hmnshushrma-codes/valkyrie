import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Job } from "../api/client";
import { job } from "../test/mockApi";
import { formatTimeLeft, JobProgress } from "./Progress";

const running = (progress: object) =>
  job({ status: "running", result: undefined, progress: { done: 1, total: 4, bytes_done: 2_500_000_000, bytes_total: 10_000_000_000, current: "/src/trip/drone.mp4", ...progress } }) as Job;

describe("JobProgress", () => {
  it("shows the file being copied with its own bar, plus speed and time left", () => {
    render(<JobProgress job={running({ phase: "copying", file_bytes: 1_000_000_000, file_size: 4_000_000_000, bytes_per_sec: 120_000_000, eta_seconds: 63 })} label="Copying" />);
    expect(screen.getByRole("progressbar", { name: "Copying" })).toHaveAttribute("aria-valuetext", "25%");
    const file = screen.getByRole("progressbar", { name: "Copying drone.mp4" });
    expect(file).toHaveAttribute("aria-valuetext", "25%");
    expect(screen.getByTestId("file-progress")).toHaveTextContent("1.0 GB of 4.0 GB");
    expect(screen.getByTestId("rate")).toHaveTextContent("120 MB/s · about 1 min left");
  });

  it("says Checking while the copy is verified", () => {
    render(<JobProgress job={running({ phase: "verifying", file_bytes: 3_000_000_000, file_size: 4_000_000_000 })} label="Copying" />);
    expect(screen.getByRole("progressbar", { name: "Checking drone.mp4" })).toHaveAttribute("aria-valuetext", "75%");
    expect(screen.queryByTestId("rate")).toBeNull(); // no speed yet: nothing made up
  });

  it("handles empty files and Windows paths", () => {
    render(<JobProgress job={running({ phase: "verifying", current: "C:\\cam\\empty.txt", file_size: 0 })} label="Copying" />);
    expect(screen.getByRole("progressbar", { name: "Checking empty.txt" })).toHaveAttribute("aria-valuetext", "100%");
    expect(screen.getByText("empty file")).toBeInTheDocument();
  });

  it("scan and undo jobs keep the plain view", () => {
    render(<JobProgress job={running({ kind: "scan", phase: undefined })} label="Scanning" />);
    expect(screen.queryByTestId("file-progress")).toBeNull();
    expect(screen.getByText("/src/trip/drone.mp4")).toBeInTheDocument();
  });

  it("a finished job drops the file bar and the speed", () => {
    render(<JobProgress job={{ ...running({ phase: "copying", file_size: 5, file_bytes: 5, bytes_per_sec: 9 }), status: "succeeded" }} label="Copying" />);
    expect(screen.queryByTestId("file-progress")).toBeNull();
    expect(screen.queryByTestId("rate")).toBeNull();
  });
});

describe("formatTimeLeft", () => {
  it.each([
    [3, "a few seconds left"],
    [41, "about 50 s left"],
    [63, "about 1 min left"],
    [1500, "about 25 min left"],
    [3600 + 25 * 60, "about 1 h 25 min left"],
    [3600 * 30, "about 30 h left"],
  ])("%i s", (s, want) => expect(formatTimeLeft(s)).toBe(want));
});
