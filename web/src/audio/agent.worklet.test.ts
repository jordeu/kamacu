import { afterEach, expect, it, vi } from "vitest";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetModules();
});

async function worklet() {
  const postMessage = vi.fn();
  const port = { postMessage, onmessage: vi.fn() };
  interface Processor {
    process(inputs: Float32Array[][], outputs: Float32Array[][]): boolean;
  }
  let instance!: Processor;
  vi.stubGlobal("AudioWorkletProcessor", class { port = port; });
  vi.stubGlobal("registerProcessor", (name: string, Processor: new () => Processor) => {
    expect(name).toEqual("kamacu-agent-audio");
    instance = new Processor();
  });
  await import("./agent.worklet");
  return {
    postMessage,
    route: (capture: boolean, playback: boolean) => port.onmessage({ data: { capture, playback } }),
    play: (sample: number) => port.onmessage({ data: new Int16Array(960).fill(sample).buffer }),
    render: (sample = 0, size = 960) => {
      const out = new Float32Array(size);
      expect(instance.process([[new Float32Array(size).fill(sample)]], [[out]])).toBe(true);
      return out;
    },
  };
}

it("never plays local mic input and discards a partial capture on stop", async () => {
  const processor = await worklet();
  expect(processor.render(0.5).every(n => n === 0)).toBe(true);
  processor.route(true, false);
  processor.render(0.5, 128);
  processor.route(false, false);
  processor.render(1);
  expect(processor.postMessage).not.toHaveBeenCalled();
  processor.route(true, false);
  expect(processor.render(-0.5).every(n => n === 0)).toBe(true);
  expect(processor.postMessage).toHaveBeenCalledOnce();
  const frame = new Int16Array(processor.postMessage.mock.calls[0][0]);
  expect(frame.length).toBe(960);
  expect(frame.every(n => n === -16384)).toBe(true);
});

it("preserves playback across listener changes and drops queued samples on stop", async () => {
  const processor = await worklet();
  processor.route(false, true);
  processor.play(8192);
  processor.play(16384);
  expect(processor.render(0, 128)[0]).toBe(0.25);
  processor.route(true, true);
  expect(processor.render(0, 128)[0]).toBe(0.25);
  processor.route(true, false);
  expect(processor.render()[0]).toBe(0);
});

it("limits delayed playback and never waits indefinitely for a second frame", async () => {
  const processor = await worklet();
  processor.route(false, true);
  processor.play(16384);
  expect(processor.render()[0]).toBe(0);
  expect(processor.render()[0]).toBe(0.5);
  for (let i = 1; i <= 8; i++) processor.play(i * 1024);
  expect(processor.render()[0]).toBe(4 / 32);
});
