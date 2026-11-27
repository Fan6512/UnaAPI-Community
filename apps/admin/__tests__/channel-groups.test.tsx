import { afterEach, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { ChannelsClient } from "@/components/channels/channels-client";

vi.mock("@/components/channels/channel-row", () => ({ ChannelRow: ({ item }: { item: { name: string } }) => <tr><td>{item.name}</td></tr> }));
vi.mock("@/components/channels/channel-editor", () => ({ ChannelEditor: () => null }));
vi.mock("@/components/channels/credential-editor", () => ({ CredentialEditor: () => null }));
vi.mock("@/components/channels/mappings-dialog", () => ({ MappingsDialog: () => null }));
vi.mock("@/components/channels/unified-onboarding", () => ({ UnifiedOnboarding: () => null }));
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it("groups only the current page by provider without merging channel identities", async () => {
  const items = [{ id: "a", name: "Key A", provider: "provider-one" }, { id: "b", name: "Key B", provider: "provider-two" }, { id: "c", name: "Key C", provider: "provider-one" }];
  const fetcher = vi.fn(async () => new Response(JSON.stringify({ data: { items, total: 60, page: 1, page_size: 20 } })));
  vi.stubGlobal("fetch", fetcher);
  render(<ChannelsClient role="admin" />);
  await screen.findByText("provider-one · 2 个渠道");
  expect(screen.getByText("provider-two · 1 个渠道")).toBeInTheDocument();
  for (const name of ["Key A", "Key B", "Key C"]) expect(screen.getAllByText(name)).toHaveLength(1);
  fireEvent.click(screen.getByLabelText("按服务商分组"));
  expect(screen.queryByText(/provider-one · /)).toBeNull();
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(items.map(item => item.id)).toEqual(["a", "b", "c"]);
});
