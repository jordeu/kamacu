import { afterEach, expect, it, vi } from "vitest";
import { browserIssue, startAudio } from "./connection";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function devices() {
  vi.useFakeTimers();
  const track = { stop: vi.fn(), enabled: true };
  const ctx = {
    resume: vi.fn(), close: vi.fn(),
    audioWorklet: { addModule: vi.fn() },
    createMediaStreamSource: () => ({ connect: () => processor }),
  };
  const port = { postMessage: vi.fn(), close: vi.fn(), onmessage: (event: {data: ArrayBuffer}) => { void event; } };
  const processor = { port, connect: vi.fn(), disconnect: vi.fn() };
  const socket = {
    send: vi.fn(), close: vi.fn(), readyState: 1, bufferedAmount: 0,
    onopen: () => {}, onmessage: (event: {data: string | ArrayBuffer}) => { void event; },
  };
  const getUserMedia = vi.fn(async () => ({ getTracks: () => [track], getAudioTracks: () => [track] }));
  vi.stubGlobal("navigator", { mediaDevices: { getUserMedia } });
  vi.stubGlobal("location", new URL("https://kamacu.example/terminal"));
  vi.stubGlobal("AudioContext", vi.fn(function () { return ctx; }));
  vi.stubGlobal("AudioWorkletNode", vi.fn(function () { return processor; }));
  vi.stubGlobal("window", { isSecureContext: true, AudioContext, AudioWorkletNode, setInterval });
  vi.stubGlobal("WebSocket", Object.assign(vi.fn(function () { return socket; }), { OPEN: 1 }));
  const callbacks = { ready: vi.fn(), routes: vi.fn(), failed: vi.fn() };
  return { track, ctx, socket, port, getUserMedia, callbacks };
}

it("requires a secure context before asking for the microphone", () => {
  const { getUserMedia } = devices();
  vi.stubGlobal("window", { isSecureContext: false });
  expect(browserIssue()).toMatch(/HTTPS/);
  expect(getUserMedia).not.toHaveBeenCalled();
});

it("only streams in active directions and drops frames when the network is backed up", async () => {
  const { socket, port, callbacks, track } = devices();
  expect(browserIssue()).toBeUndefined();
  const { stop } = startAudio(true, callbacks);
  await vi.advanceTimersByTimeAsync(0);
  expect(WebSocket).toHaveBeenCalledWith(expect.objectContaining({ href: "wss://kamacu.example/api/audio/ws" }));
  socket.onopen();
  expect(socket.send).toHaveBeenCalledExactlyOnceWith('{"type":"start","includeExisting":true}');
  socket.send.mockClear();
  const frame = { data: new ArrayBuffer(1920) };
  socket.onmessage({ data: '{"type":"ready"}' });
  expect(callbacks.ready).toHaveBeenCalledOnce();
  socket.onmessage(frame);
  port.onmessage(frame);
  expect(socket.send).not.toHaveBeenCalled();
  expect(port.postMessage).not.toHaveBeenCalled();
  socket.onmessage({ data: '{"type":"state","listening":["a"],"playing":["b"]}' });
  port.onmessage(frame);
  socket.onmessage(frame);
  expect(socket.send).toHaveBeenCalledExactlyOnceWith(frame.data);
  expect(port.postMessage).toHaveBeenLastCalledWith(frame.data, [frame.data]);
  socket.bufferedAmount = 3 * frame.data.byteLength;
  port.onmessage(frame);
  socket.bufferedAmount = 0;
  socket.onmessage({ data: '{"type":"state","warning":"paused"}' });
  port.onmessage(frame);
  socket.onmessage(frame);
  expect(socket.send).toHaveBeenCalledOnce();
  expect(port.postMessage).toHaveBeenLastCalledWith({ capture: false, playback: false });
  stop();
  stop();
  expect(track.stop).toHaveBeenCalledOnce();
  expect(socket.close).toHaveBeenCalledOnce();
  expect(callbacks.failed).not.toHaveBeenCalled();
});

it("mutes capture through route changes without silencing replies", async () => {
  const { socket, port, callbacks, track } = devices();
  const audio = startAudio(false, callbacks);
  await vi.advanceTimersByTimeAsync(0);
  socket.onopen();
  socket.send.mockClear();
  const state = { data: '{"type":"state","listening":["a"],"playing":["a"]}' };
  const frame = { data: new ArrayBuffer(1920) };
  socket.onmessage(state);
  audio.setMuted(true);
  expect(track.enabled).toBe(false);
  socket.onmessage(state);
  expect(port.postMessage).toHaveBeenLastCalledWith({ capture: false, playback: true });
  port.onmessage(frame);
  expect(socket.send).not.toHaveBeenCalled();
  socket.onmessage(frame);
  expect(port.postMessage).toHaveBeenLastCalledWith(frame.data, [frame.data]);
  audio.setMuted(false);
  expect(track.enabled).toBe(true);
  port.onmessage(frame);
  expect(socket.send).toHaveBeenCalledExactlyOnceWith(frame.data);
  audio.stop();
});

it("releases the microphone and speaker on missed heartbeats and ignores late replies", async () => {
  const { socket, ctx, track, callbacks } = devices();
  startAudio(false, callbacks);
  await vi.advanceTimersByTimeAsync(0);
  socket.onopen();
  await vi.advanceTimersByTimeAsync(6000);
  expect(socket.send).toHaveBeenLastCalledWith("ping");
  socket.onmessage({ data: '{"type":"heartbeat"}' });
  await vi.advanceTimersByTimeAsync(8000);
  expect(socket.close).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(2000);
  expect(callbacks.failed).toHaveBeenCalledExactlyOnceWith(expect.stringMatching(/Lost the connection/));
  expect(vi.getTimerCount()).toBe(0);
  expect(track.stop).toHaveBeenCalledOnce();
  expect(ctx.close).toHaveBeenCalledOnce();
  expect(socket.close).toHaveBeenCalledOnce();
  socket.onmessage({ data: '{"type":"ready"}' });
  expect(callbacks.ready).not.toHaveBeenCalled();
});
