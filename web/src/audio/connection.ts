import processorURL from "./agent.worklet.ts?worker&url";

const frameBytes = 1920;
const timeout = 9_000;

export interface AudioRoutes {
  listening: string[];
  playing: string[];
  warning?: string;
}

export function browserIssue(): string | undefined {
  if (!window.isSecureContext) return "Open Kamacu over HTTPS to share your microphone and speakers.";
  if (!navigator.mediaDevices?.getUserMedia || !window.AudioContext || !window.AudioWorkletNode) {
    return "This browser does not support microphone and audio sharing.";
  }
}

function failure(error: unknown) {
  switch ((error as Error)?.name) {
    case "NotAllowedError": return "Microphone access was denied. Allow it in your browser’s site settings and try again.";
    case "NotFoundError": return "No microphone was found. Connect a microphone and try again.";
    case "NotReadableError": return "The microphone is unavailable. Check your audio settings and try again.";
    default: return "Could not start browser audio. Check the microphone and speakers and try again.";
  }
}

interface Callbacks {
  ready: () => void;
  routes: (value: AudioRoutes) => void;
  failed: (message: string) => void;
}

// Return controls immediately, including while permission is pending.
// A late permission grant must never resurrect a stopped connection.
export function startAudio(includeExisting: boolean, callbacks: Callbacks) {
  let stopped = false;
  let ctx: AudioContext | undefined;
  let stream: MediaStream | undefined;
  let node: AudioWorkletNode | undefined;
  let socket: WebSocket | undefined;
  let timer: number | undefined;
  let capture = false;
  let playback = false;
  let muted = false;

  function setMuted(value: boolean) {
    if (stopped) return;
    muted = value;
    stream?.getAudioTracks().forEach((track) => { track.enabled = !muted; });
    // Drop partial capture frames as well. Playback and heartbeats continue.
    node?.port.postMessage({ capture: capture && !muted, playback });
  }

  function stop() {
    if (stopped) return;
    stopped = true;
    clearInterval(timer);
    stream?.getTracks().forEach((track) => track.stop());
    node?.disconnect();
    node?.port.close();
    if (ctx && ctx.state !== "closed") void ctx.close();
    socket?.close();
  }

  function fail(message: string) {
    if (stopped) return;
    stop();
    callbacks.failed(message);
  }

  async function connect() {
    const audio = new AudioContext({ sampleRate: 48000, latencyHint: "interactive" });
    ctx = audio;
    // Resume in the user's click handler so playback is allowed on mobile.
    await audio.resume();
    if (stopped) return;
    stream = await navigator.mediaDevices.getUserMedia({
      audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true },
    });
    if (stopped) {
      stream.getTracks().forEach((track) => track.stop());
      return;
    }
    const mic = stream.getAudioTracks()[0];
    mic.enabled = !muted;
    mic.onended = () => fail("Microphone access ended. Audio sharing stopped.");
    await audio.audioWorklet.addModule(processorURL);
    if (stopped) return;
    const processor = new AudioWorkletNode(audio, "kamacu-agent-audio", {
      numberOfInputs: 1, numberOfOutputs: 1, outputChannelCount: [1], channelCount: 1, channelCountMode: "explicit",
    });
    node = processor;
    processor.onprocessorerror = () => fail("The browser audio processor stopped.");
    audio.createMediaStreamSource(stream).connect(processor).connect(audio.destination);
    const url = new URL("/api/audio/ws", location.href);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(url);
    socket = ws;
    ws.binaryType = "arraybuffer";
    let last = Date.now();
    timer = window.setInterval(() => {
      if (Date.now() - last > timeout) {
        fail("Lost the connection to Kamacu. Audio sharing stopped.");
      } else if (ws.readyState === WebSocket.OPEN) {
        ws.send("ping");
      }
    }, 2000);
    ws.onopen = () => {
      if (!stopped) ws.send(JSON.stringify({ type: "start", includeExisting }));
    };
    ws.onclose = (event) => fail(event.reason || "The audio connection closed. Share again to reconnect.");
    ws.onmessage = ({ data }) => {
      if (stopped) return;
      last = Date.now();
      if (data instanceof ArrayBuffer) {
        if (playback && data.byteLength === frameBytes) processor.port.postMessage(data, [data]);
        return;
      }
      try {
        const message = JSON.parse(data);
        if (message.type === "ready") callbacks.ready();
        if (message.type === "state") {
          const { listening = [], playing = [], warning } = message;
          capture = listening.length > 0;
          playback = playing.length > 0;
          processor.port.postMessage({ capture: capture && !muted, playback });
          callbacks.routes({ listening, playing, warning });
        }
      } catch {
        fail("Kamacu sent an invalid audio message.");
      }
    };
    processor.port.onmessage = ({ data }) => {
      if (!stopped && !muted && capture && ws.readyState === WebSocket.OPEN && ws.bufferedAmount < 3 * frameBytes) {
        ws.send(data);
      }
    };
  }

  void connect().catch((error) => fail(failure(error)));
  return { stop, setMuted };
}
