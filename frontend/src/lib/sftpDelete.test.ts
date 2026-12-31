import { describe, it, expect } from "vitest";
import { deleteQuestion } from "./sftpDelete";

describe("deleteQuestion", () => {
  it("names the one, what it is and where", () => {
    expect(deleteQuestion([{ path: "/srv/ops-notes", isDir: true }], "web1")).toEqual({
      title: "Delete folder on web1?",
      message: "/srv/ops-notes\n\nOnly an empty folder can be deleted. This cannot be undone.",
    });
    expect(deleteQuestion([{ path: "/etc/motd", isDir: false }]).title).toBe("Delete file?");
  });
  it("lists several, folders marked, and counts the rest", () => {
    const q = deleteQuestion([{ path: "/a/d", isDir: true }, ...Array.from({ length: 9 }, (_, i) => ({ path: `/a/f${i}`, isDir: false }))], "web1");
    expect(q.title).toBe("Delete 1 folder and 9 files on web1?");
    expect(q.message).toContain("d/\nf0\n");
    expect(q.message).toContain("... and 2 more");
  });
});
