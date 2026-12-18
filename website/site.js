const viewer = document.querySelector("dialog");
const viewport = viewer.querySelector(".viewport");
const preview = viewer.querySelector("img");
const [previous, next, zoom, dismiss] = viewer.querySelectorAll("button");
const shots = [...document.querySelectorAll(".shot, a.example")];
let current;

function setZoom(enlarged, x = 0.5, y = 0.5) {
  zoom.setAttribute("aria-pressed", enlarged);
  viewport.scrollLeft = x * preview.width - viewport.clientWidth / 2;
  viewport.scrollTop = y * preview.height - viewport.clientHeight / 2;
}

function show(index) {
  current = (index + shots.length) % shots.length;
  const link = shots[current];
  preview.src = link.href;
  preview.alt = link.dataset.alt || link.querySelector("img").alt;
  viewer.querySelector("span").textContent = `${current + 1} / ${shots.length} · ${link.dataset.title}`;
  if (!viewer.open) viewer.showModal();
  setZoom(false);
}

shots.forEach((link, index) => {
  link.addEventListener("click", event => {
    if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    show(index);
  });
});

dismiss.addEventListener("click", () => viewer.close());
previous.addEventListener("click", () => show(current - 1));
next.addEventListener("click", () => show(current + 1));
zoom.addEventListener("click", () => setZoom(zoom.getAttribute("aria-pressed") !== "true"));
preview.addEventListener("click", event => {
  setZoom(zoom.getAttribute("aria-pressed") !== "true", event.offsetX / preview.width, event.offsetY / preview.height);
});
viewer.addEventListener("click", event => {
  if (event.target === viewer || event.target === viewport) viewer.close();
});
viewer.addEventListener("keydown", event => {
  if (zoom.getAttribute("aria-pressed") === "true") return;
  if (event.key === "ArrowLeft") show(current - 1);
  if (event.key === "ArrowRight") show(current + 1);
});

// The desktop tour always shows one screenshot. On phones each panel can collapse.
const compact = matchMedia("(max-width: 760px)");
const panels = [...document.querySelectorAll(".steps details")];

function syncTour() {
  if (!compact.matches && !panels.some(panel => panel.open)) panels[0].open = true;
  for (const panel of panels) {
    panel.querySelector("summary").setAttribute("aria-disabled", !compact.matches && panel.open);
  }
}

compact.addEventListener("change", syncTour);
for (const panel of panels) {
  const summary = panel.querySelector("summary");
  panel.addEventListener("toggle", syncTour);
  summary.addEventListener("click", event => {
    if (!compact.matches && panel.open) event.preventDefault();
    if (compact.matches && !panel.open) {
      // The previous panel may have closed above this one.
      requestAnimationFrame(() => summary.scrollIntoView({ block: "start" }));
    }
  });
}
syncTour();

// These examples change only the sample cards on this page.
for (const demo of document.querySelectorAll(".demo")) {
  const button = demo.querySelector("button");
  const before = demo.querySelector(".before");
  const after = demo.querySelector(".after");
  const action = button.textContent;
  button.hidden = false;
  button.addEventListener("click", () => {
    before.hidden = !before.hidden;
    after.hidden = !before.hidden;
    button.textContent = before.hidden ? button.dataset.next : action;
  });
}
