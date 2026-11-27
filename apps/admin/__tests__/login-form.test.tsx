import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { LoginForm, MFAEnrollmentForm } from "@/components/auth-forms";
import { copyText } from "@/lib/copy-text";

describe("LoginForm", () => {
  it("renders an accessible admin-only login form", () => {
    render(<LoginForm />);
    expect(screen.getByRole("textbox", { name: "管理员邮箱" })).toBeInTheDocument();
    expect(screen.getByLabelText("密码")).toHaveAttribute("autocomplete", "current-password");
    expect(screen.getByRole("button", { name: "继续安全验证" })).toBeInTheDocument();
  });
});

describe("copyText", () => {
  it("falls back to execCommand when Clipboard API is unavailable on HTTP", async () => {
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
    const execCommand = vi.fn(() => true);
    Object.defineProperty(document, "execCommand", { configurable: true, value: execCommand });
    try {
      await copyText("recovery-code");
      expect(execCommand).toHaveBeenCalledWith("copy");
      expect(document.querySelector("textarea")).toBeNull();
    } finally {
      Reflect.deleteProperty(navigator, "clipboard");
      Reflect.deleteProperty(document, "execCommand");
    }
  });
});


describe("MFAEnrollmentForm", () => {
  it("renders a scan-sized QR code without the global icon dimensions", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
      secret: "TESTONLYKEY",
      uri: "otpauth://totp/UnaAPI:admin@example.com?secret=TESTONLYKEY&issuer=UnaAPI",
    }), { status: 200, headers: { "content-type": "application/json" } })));
    try {
      render(<MFAEnrollmentForm />);
      const title = await screen.findByTitle("UnaAPI 管理员 TOTP 绑定二维码");
      expect(title.closest("svg")).toHaveAttribute("width", "240");
      expect(screen.getByRole("button", { name: "复制密钥" })).toBeInTheDocument();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
