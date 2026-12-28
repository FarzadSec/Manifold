import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";

import TunnelBenchCard, {
  BenchReportView,
} from "@/pages/tunnels/TunnelBenchCard";
import type {
  BenchResult,
  TunnelBenchReport,
  TunnelBenchState,
} from "@/generated/types";
import { HttpUtil, Msg } from "@/utils";
import { renderWithProviders } from "./test-utils";

// Values sit in Unicode isolates inside translated text; what a reader sees has none.
const plain = (text: string) => text.replace(/[\u2068\u2069]/g, "").trim();
const withoutIsolates = { normalizer: plain };

function result(over: Partial<BenchResult>): BenchResult {
  return {
    key: "l3:xdi:client",
    kind: "l3",
    carrier: "xdi",
    dialer: "client",
    engine: 2,
    state: "ok",
    stage: "full",
    score: 92.4,
    tcpScore: 90,
    udpScore: 96,
    tcp: true,
    udp: true,
    downMbps: 100,
    upMbps: 100,
    loadDownMbps: 100,
    loadUpMbps: 100,
    loadLatencyMs: 50,
    latencyMs: 40,
    jitterMs: 1,
    loss: 0,
    udpDownMbps: 80,
    udpUpMbps: 80,
    udpLatencyMs: 40,
    udpJitterMs: 1,
    udpLoss: 0,
    udpDownLoss: 0,
    udpUpLoss: 0,
    streams: 8,
    streamErrors: 0,
    setupMs: 300,
    packetMtu: 1360,
    bytes: 1,
    rounds: 3,
    failedRounds: 0,
    spread: 6,
    hold: { state: "ok", idle: "ok" },
    ...over,
  } as BenchResult;
}

function report(over: Partial<TunnelBenchReport>): TunnelBenchReport {
  return {
    id: "abcdef0123456789abcdef01",
    proto: 2,
    state: "done",
    stage: "hold",
    initiator: true,
    role: "client",
    peer: "198.51.100.7",
    peerVersion: "0.28.0",
    profile: "standard",
    current: "",
    phase: "",
    done: 10,
    total: 10,
    round: 0,
    rounds: 0,
    leftSeconds: 0,
    results: [],
    tuning: [],
    findings: [],
    notes: [],
    warnings: [],
    bytes: 1 << 30,
    maxBytes: 1 << 31,
    addr4: "203.0.113.10",
    addr6: "",
    peerAddr4: "198.51.100.7",
    peerAddr6: "",
    port: 61000,
    startedAt: 1,
    finishedAt: 2,
    ...over,
  };
}

const best = result({ mtu: 1360, tuned: true });
const second = result({
  key: "reverse:tcpmux",
  kind: "reverse",
  carrier: undefined,
  transport: "tcpmux",
  dialer: undefined,
  score: 70,
  tcpScore: 95,
  udpScore: 40,
  hold: { state: "cut", idle: "dead" },
});

const answers: Record<string, unknown> = {};
beforeEach(() => {
  for (const key of Object.keys(answers)) delete answers[key];
  vi.mocked(HttpUtil.get).mockImplementation(async (url: string) =>
    url in answers ? new Msg(true, "", answers[url]) : new Msg(true, "", []),
  );
});

function openCreate(name: string) {
  const row = screen.getByText(name).closest("tr") as HTMLElement;
  fireEvent.click(within(row).getByRole("button", { name: /Create tunnel/ }));
}

describe("tunnel test report", () => {
  it("lists every working tunnel best first, for TCP services by their own score", async () => {
    renderWithProviders(
      <BenchReportView
        report={report({
          results: [
            best,
            second,
            result({
              key: "gre",
              kind: "gre",
              state: "failed",
              reason: "noAnswer",
            }),
          ],
          findings: ["loss", "udpBlocked"],
          path: { loss: 3, tcp: true, udp: false } as TunnelBenchReport["path"],
        })}
        onOpenForm={vi.fn()}
      />,
    );
    const names = () =>
      screen.getAllByText(/BackPack .* · /).map((el) => el.textContent);
    expect(names()).toEqual([
      "BackPack 2.1 · xdi direct",
      "BackPack 2.1 · tcpmux",
    ]);
    expect(
      screen.getAllByRole("button", { name: /Create tunnel/ }),
    ).toHaveLength(2);
    expect(
      screen.getByText(
        "The path between the two servers loses about 3% of packets and blocks UDP.",
        withoutIsolates,
      ),
    ).toBeTruthy();
    expect(screen.getByText("Did not work (1)")).toBeTruthy();
    fireEvent.click(screen.getByText("TCP services"));
    await waitFor(() =>
      expect(names()).toEqual([
        "BackPack 2.1 · tcpmux",
        "BackPack 2.1 · xdi direct",
      ]),
    );
  });

  it("makes the tunnel with a name and ports alone, and says when both ends are up", async () => {
    answers["/panel/api/tunnels/inboundPorts"] = [
      {
        id: 1,
        remark: "a",
        protocol: "vless",
        tag: "a",
        port: 443,
        forwards: [{ listen: "443", proto: "tcp" }],
      },
      {
        id: 2,
        remark: "w",
        protocol: "wireguard",
        tag: "w",
        port: 51820,
        forwards: [{ listen: "51820", proto: "udp" }],
      },
    ];
    answers["/panel/api/tunnels/relays"] = [
      {
        id: 7,
        name: "uk",
        url: "https://198.51.100.7:2053/x/",
        version: "",
        createdAt: 0,
      },
    ];
    answers["/panel/api/tunnels/bench/created/12"] = {
      local: {
        id: 12,
        state: "up",
        latencyMs: 41,
        loss: 0,
        rxBytes: 0,
        txBytes: 0,
        since: 0,
      },
      remote: {
        id: 3,
        state: "up",
        latencyMs: 41,
        loss: 0,
        rxBytes: 0,
        txBytes: 0,
        since: 0,
      },
      remoteKnown: true,
      port: 61003,
      listener: "server",
    };
    const post = vi
      .mocked(HttpUtil.post)
      .mockResolvedValue(
        new Msg(true, "", { tunnel: { id: 12 }, other: "relay" }),
      );
    renderWithProviders(
      <BenchReportView
        report={report({ results: [best, second] })}
        onOpenForm={vi.fn()}
      />,
    );
    // The relay list is read when the report shows, before a tunnel is chosen.
    await waitFor(() => expect(HttpUtil.get).toHaveBeenCalled());
    await new Promise((done) => setTimeout(done, 50));
    openCreate("BackPack 2.1 · xdi direct");
    const dialog = await screen.findByRole("dialog");
    await waitFor(() =>
      expect(within(dialog).getByDisplayValue("443, 51820/udp")).toBeTruthy(),
    );
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Create tunnel" }),
    );
    await waitFor(
      () =>
        expect(
          within(dialog).getByText("The tunnel is up on both servers."),
        ).toBeTruthy(),
      { timeout: 5000 },
    );
    const [url, body] = post.mock.calls.at(-1)!;
    expect(url).toBe("/panel/api/tunnels/bench/create");
    expect(body).toEqual({
      id: "abcdef0123456789abcdef01",
      key: "l3:xdi:client",
      name: "xdi-198.51.100.7",
      forwardsText: "443, 51820/udp",
      other: "relay",
      relayId: 7,
    });
  });

  it("on the relay, creates its own end and shows the code for the other one", async () => {
    const post = vi
      .mocked(HttpUtil.post)
      .mockResolvedValue(
        new Msg(true, "", {
          tunnel: { id: 4 },
          other: "code",
          code: "manifold-tunnel://abc",
        }),
      );
    answers["/panel/api/tunnels/bench/created/4"] = {
      remoteKnown: false,
      port: 0,
    };
    renderWithProviders(
      <BenchReportView
        report={report({ role: "server", initiator: false, results: [second] })}
        onOpenForm={vi.fn()}
      />,
    );
    openCreate("BackPack 2.1 · tcpmux");
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Create tunnel" }),
    );
    expect(
      await within(dialog).findByDisplayValue("manifold-tunnel://abc"),
    ).toBeTruthy();
    expect(post.mock.calls.at(-1)![1]).toMatchObject({
      other: "code",
      relayId: 0,
    });
  });

  it("offers the other server only while its link allows it", async () => {
    const grant = {
      id: "abcdef0123456789abcdef01",
      until: Date.now() + 1e6,
      peer: "198.51.100.7",
      given: false,
    };
    const view = (g: typeof grant) =>
      renderWithProviders(
        <BenchReportView
          report={report({ results: [best] })}
          grant={g}
          onOpenForm={vi.fn()}
        />,
      );
    const own = view(grant);
    openCreate("BackPack 2.1 · xdi direct");
    expect(await screen.findByLabelText(/sets it up by itself/)).toHaveProperty(
      "checked",
      true,
    );
    own.unmount();
    view({ ...grant, id: "another test" });
    openCreate("BackPack 2.1 · xdi direct");
    await screen.findByRole("dialog");
    expect(screen.queryByLabelText(/sets it up by itself/)).toBeNull();
  });
});

describe("tunnel test card", () => {
  const state = (over: Partial<TunnelBenchState>): TunnelBenchState => ({
    catalogue: [],
    profiles: [],
    ...over,
  });

  it("shows the link waiting for the other server, with its ports", async () => {
    answers["/panel/api/tunnels/bench/state"] = state({
      active: report({ state: "waiting", role: "server", initiator: false }),
      link: {
        code: "manifold-tunnel-test://abc",
        role: "server",
        url: "https://r.example.com/",
        addr4: "198.51.100.7",
        addr6: "",
        port: 41000,
        expires: Date.now() + 60_000,
        allow: true,
      },
    });
    renderWithProviders(<TunnelBenchCard onOpenForm={vi.fn()} />);
    await waitFor(() =>
      expect(
        screen.getByText("Waiting for the other server to run this link"),
      ).toBeTruthy(),
    );
    expect(screen.getByDisplayValue("manifold-tunnel-test://abc")).toBeTruthy();
    expect(
      screen.getByText(/uses ports 41000 to 41128/, withoutIsolates),
    ).toBeTruthy();
    // A link waiting here holds the server; another test cannot start beside it.
    expect(
      screen
        .getByRole("button", { name: /Run a test link/ })
        .hasAttribute("disabled"),
    ).toBe(true);
  });

  it("lets the other server create a tunnel only when the admin turns that on", async () => {
    answers["/panel/api/tunnels/bench/state"] = state({});
    const post = vi
      .mocked(HttpUtil.post)
      .mockResolvedValue(new Msg(false, "x", null));
    renderWithProviders(<TunnelBenchCard onOpenForm={vi.fn()} />);
    fireEvent.click(
      await screen.findByRole("button", { name: /Make a test link/ }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText(/reaches every service the panel's server can/),
    ).toBeTruthy();
    fireEvent.click(
      within(dialog).getByRole("button", { name: /Make the link/ }),
    );
    await waitFor(() => expect(post).toHaveBeenCalled(), { timeout: 5000 });
    expect(post.mock.calls.at(-1)![1]).toMatchObject({ allow: false });
  });

  // A test lets the other server send traffic into this one, whichever side made the link (INFRA-04).
  it("warns to test only with a trusted server, on both sides of a link", async () => {
    answers["/panel/api/tunnels/bench/state"] = state({});
    const card = renderWithProviders(<TunnelBenchCard onOpenForm={vi.fn()} />);
    fireEvent.click(
      await screen.findByRole("button", { name: /Make a test link/ }),
    );
    const making = await screen.findByRole("dialog");
    expect(
      within(making).getByText(
        /Test only with a server that is yours or that you trust/,
      ),
    ).toBeTruthy();
    card.unmount();

    renderWithProviders(<TunnelBenchCard onOpenForm={vi.fn()} />);
    fireEvent.click(
      await screen.findByRole("button", { name: /Run a test link/ }),
    );
    const running = await screen.findByRole("dialog");
    expect(
      within(running).getByText(
        /Test only with a server that is yours or that you trust/,
      ),
    ).toBeTruthy();
  });

  it("says how long is left, and what a test of the chosen tunnels takes before it starts", async () => {
    answers["/panel/api/tunnels/bench/state"] = state({
      active: report({
        state: "running",
        stage: "full",
        round: 2,
        rounds: 3,
        leftSeconds: 250,
        done: 5,
      }),
    });
    const running = renderWithProviders(
      <TunnelBenchCard onOpenForm={vi.fn()} />,
    );
    expect(
      await screen.findByText("About 4 minutes left", withoutIsolates),
    ).toBeTruthy();
    expect(screen.getByText("Round 2 of 3", withoutIsolates)).toBeTruthy();
    running.unmount();

    const candidates = ["gre", "gretap", "ipip"].map((key) => ({
      key,
      kind: key,
    }));
    answers["/panel/api/tunnels/bench/state"] = state({
      catalogue: candidates,
      profiles: [
        {
          name: "standard",
          finalists: 5,
          rounds: 3,
          tuned: 2,
          maxBytes: 0,
          minutes: 0,
          baseBytes: 1024 ** 3,
          candidateBytes: 512 * 1024 ** 2,
          baseSeconds: 300,
          candidateSeconds: 60,
        },
      ],
    });
    renderWithProviders(<TunnelBenchCard onOpenForm={vi.fn()} />);
    await waitFor(() =>
      expect(
        screen
          .getByRole("button", { name: /Run a test link/ })
          .hasAttribute("disabled"),
      ).toBe(false),
    );
    fireEvent.click(screen.getByRole("button", { name: /Run a test link/ }));
    expect(
      await screen.findByText(
        "About 8 min and at most 2.50 GB between the servers. A path that cuts connections can take up to twice as long.",
        withoutIsolates,
      ),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("checkbox", { name: "GRETAP" }));
    expect(
      await screen.findByText(
        "About 7 min and at most 2.00 GB between the servers. A path that cuts connections can take up to twice as long.",
        withoutIsolates,
      ),
    ).toBeTruthy();
  });
});
