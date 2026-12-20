// The Android WebView appends this marker. It changes presentation only.
export function isTV() {
  return typeof navigator !== "undefined" && /\bKamacuTV\/1\b/.test(navigator.userAgent);
}
