// Runs on the browser's audio rendering thread. Microphone samples are sent
// only to the server. The output contains only the agents' return audio.
declare class AudioWorkletProcessor {
  readonly port: MessagePort;
}
declare function registerProcessor(name: string, ctor: typeof AudioWorkletProcessor): void;

const samples = 960; // 20 ms, 48 kHz mono

class AgentAudio extends AudioWorkletProcessor {
  private capture = false;
  private frame = new Int16Array(samples);
  private filled = 0;
  private queue: Int16Array[] = [];
  private index = 0;
  private wait = samples;

  constructor() {
    super();
    this.port.onmessage = ({ data }) => {
      if (data instanceof ArrayBuffer) {
        // Drop delayed audio rather than growing playback latency.
        if (this.queue.length >= 5) {
          this.queue.shift();
          this.index = 0;
        }
        this.queue.push(new Int16Array(data));
      } else {
        if (this.capture !== data.capture) {
          this.capture = data.capture;
          this.filled = 0;
        }
        if (!data.playback) {
          this.queue = [];
          this.index = 0;
          this.wait = samples;
        }
      }
    };
  }

  process(inputs: Float32Array[][], outputs: Float32Array[][]) {
    const input = inputs[0]?.[0];
    if (this.capture && input) {
      for (const sample of input) {
        this.frame[this.filled++] = Math.max(-32768, Math.min(32767, sample * 32768));
        if (this.filled === samples) {
          this.port.postMessage(this.frame.buffer, [this.frame.buffer]);
          this.frame = new Int16Array(samples);
          this.filled = 0;
        }
      }
    }
    const output = outputs[0][0];
    if (this.wait > 0 && this.queue.length === 1) {
      this.wait -= output.length;
      return true;
    }
    this.wait = 0;
    for (let i = 0; i < output.length; i++) {
      if (!this.queue.length) {
        this.wait = samples;
        break;
      }
      output[i] = this.queue[0][this.index++] / 32768;
      if (this.index === samples) {
        this.queue.shift();
        this.index = 0;
      }
    }
    return true;
  }
}

registerProcessor("kamacu-agent-audio", AgentAudio);
