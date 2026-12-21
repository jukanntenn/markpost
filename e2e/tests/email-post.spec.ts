import { APIRequestContext } from "@playwright/test";
import { test, expect } from "../lib/fixtures";
import {
  waitForBackend,
  apiLogin,
  deleteAllPosts,
  getPostKey,
  createPost,
  BACKEND_URL,
} from "../lib/helpers";

// An email post, created through the post route with kind=email and read as
// its public page (specs/backend/email-posts.md): the subject and the sender
// around a sandboxed frame that holds the sanitized message.

const message = [
  "From: Grafana <grafana-alert@bytehome.fun>",
  "To: grafana@mailrise.xyz",
  "Subject: [FIRING] Disk almost full",
  "Date: Sat, 19 Dec 2026 14:39:50 +0000",
  "Message-ID: <e2e-email-1@example.com>",
  "Content-Type: text/html; charset=utf-8",
  "",
  "<html><head><style>.state{color:#c0392b}</style></head><body>",
  '<table width="600"><tr><td class="state" bgcolor="#fdd">Disk usage is above 90%.</td></tr></table>',
  '<script>alert(1)</script><a href="https://grafana.example/a/alert">View alert</a>',
  "</body></html>",
].join("\r\n");

async function createEmailPost(
  request: APIRequestContext,
  token: string,
  postKey: string,
) {
  const resp = await request.post(`${BACKEND_URL}/${postKey}`, {
    headers: { Authorization: `Bearer ${token}` },
    data: {
      kind: "email",
      raw: Buffer.from(message).toString("base64"),
      notify_type: "failure",
    },
  });
  if (!resp.ok()) {
    throw new Error(
      `Create email post failed: ${resp.status()} ${await resp.text()}`,
    );
  }
  return resp.json();
}

test.beforeEach(async ({ page, request }) => {
  await waitForBackend(request);
  const auth = await apiLogin(request);
  await deleteAllPosts(request, auth.token);
  await page.context().clearCookies();
});

test("the page shows the sender and the sanitized message in a sandboxed frame", async ({
  page,
  request,
}) => {
  const auth = await apiLogin(request);
  const postKey = await getPostKey(request, auth.token);
  const { id } = await createEmailPost(request, auth.token, postKey);

  const response = await page.goto(`/${id}`);
  expect(response?.headers()["content-security-policy"]).toContain(
    "script-src 'self'",
  );
  await expect(page.locator("h1.email-subject")).toHaveText(
    "[FIRING] Disk almost full",
  );
  await expect(page.locator(".email-sender-name")).toHaveText("Grafana");
  await expect(page.locator(".email-sender-address")).toHaveText(
    "grafana-alert@bytehome.fun",
  );

  const frame = page.locator("iframe.email-frame");
  expect(await frame.getAttribute("sandbox")).not.toContain("allow-scripts");
  // The frame sizes itself from its document: the script runs once the document is laid out.
  await expect(frame).not.toHaveCSS("height", "0px");
  const content = page.frameLocator("iframe.email-frame");
  await expect(content.locator("td.state")).toHaveText(
    "Disk usage is above 90%.",
  );
  await expect(content.locator("td.state")).toHaveCSS(
    "color",
    "rgb(192, 57, 43)",
  );
  await expect(content.locator("script")).toHaveCount(0);
  await expect(content.locator("a")).toHaveAttribute("target", "_blank");
  await expect(content.locator("a")).toHaveAttribute(
    "href",
    "https://grafana.example/a/alert",
  );

  // The message is laid out to a fixed width: on a phone it shrinks to fit
  // the frame instead of being cut off at its right edge.
  await page.setViewportSize({ width: 390, height: 844 });
  await expect
    .poll(async () => {
      const link = await content.locator("a").boundingBox();
      const frameBox = await frame.boundingBox();
      if (!link || !frameBox) return Number.POSITIVE_INFINITY;
      return link.x + link.width - (frameBox.x + frameBox.width);
    })
    .toBeLessThanOrEqual(1);
  await expect(page.locator(".email-sender-address")).toHaveText(
    "grafana-alert@bytehome.fun",
  );
});

test("?format=raw returns the original message", async ({ request }) => {
  const auth = await apiLogin(request);
  const postKey = await getPostKey(request, auth.token);
  const { id } = await createEmailPost(request, auth.token, postKey);

  const raw = await request.get(`/${id}?format=raw`);
  expect(raw.status()).toBe(200);
  expect((raw.headers()["content-type"] || "").toLowerCase()).toContain(
    "message/rfc822",
  );
  expect(raw.headers()["content-disposition"]).toBe(
    `attachment; filename="${id}.eml"`,
  );
  expect(await raw.text()).toContain("Subject: [FIRING] Disk almost full");
  expect(await raw.text()).toContain(
    "From: Grafana <grafana-alert@bytehome.fun>",
  );
});

test("a re-delivery of one message is one post, and a request without kind is a markdown post", async ({
  request,
}) => {
  const auth = await apiLogin(request);
  const postKey = await getPostKey(request, auth.token);

  const first = await createEmailPost(request, auth.token, postKey);
  const again = await createEmailPost(request, auth.token, postKey);
  expect(again.id).toBe(first.id);

  const markdown = await createPost(
    request,
    auth.token,
    postKey,
    "Plain post",
    "**body**",
  );
  const page = await request.get(`/${markdown.id}?format=raw`);
  expect((page.headers()["content-type"] || "").toLowerCase()).toContain(
    "text/markdown",
  );
  expect(await page.text()).toBe("# Plain post\n\n**body**");

  const list = await request.get(`${BACKEND_URL}/api/v1/posts`, {
    headers: { Authorization: `Bearer ${auth.token}` },
  });
  const items: { qid: string; kind: string; sender_name?: string }[] = (
    await list.json()
  ).items;
  expect(items).toHaveLength(2);
  expect(items.find((item) => item.qid === first.id)).toMatchObject({
    kind: "email",
    sender_name: "Grafana",
    sender_address: "grafana-alert@bytehome.fun",
  });
  expect(items.find((item) => item.qid === markdown.id)).toMatchObject({
    kind: "markdown",
  });
});

test("the posts list marks an email post with its sender", async ({
  page,
  loginPage,
  request,
}) => {
  const auth = await apiLogin(request);
  const postKey = await getPostKey(request, auth.token);
  await createEmailPost(request, auth.token, postKey);

  await loginPage.goto();
  await loginPage.login("markpost", "markpost");
  await page.waitForURL("**/dashboard");
  await page.goto("/posts");
  await expect(
    page.getByRole("link", { name: "[FIRING] Disk almost full" }),
  ).toBeVisible({
    timeout: 15000,
  });
  await expect(page.getByText("Email")).toBeVisible();
  await expect(page.getByText("from Grafana")).toBeVisible();
});
