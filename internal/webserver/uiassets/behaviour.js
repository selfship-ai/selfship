(() => {
  if (window.__selfshipBehaviourWired) return;
  window.__selfshipBehaviourWired = true;

  const tip = document.createElement("div");
  tip.id = "beh-radar-tip";
  tip.hidden = true;
  document.body.appendChild(tip);
  let hot = [];

  function clearHot() {
    hot.forEach((el) => el.classList.remove("is-hot"));
    hot = [];
  }

  function fillTip(el) {
    tip.replaceChildren();
    const name = document.createElement("strong");
    name.textContent = el.dataset.radarTip || "";
    const meta = document.createElement("span");
    meta.textContent = el.dataset.radarMeta || "";
    tip.append(name, meta);
    const detail = el.dataset.radarDetail || "";
    if (detail) {
      const note = document.createElement("p");
      note.textContent = detail;
      tip.append(note);
    }
  }

  function placeTip(clientX, clientY) {
    tip.hidden = false;
    const pad = 12;
    let x = clientX + 14;
    let y = clientY + 16;
    const rect = tip.getBoundingClientRect();
    if (x + rect.width > window.innerWidth - pad) x = clientX - rect.width - 14;
    if (y + rect.height > window.innerHeight - pad) y = Math.max(pad, clientY - rect.height - 12);
    tip.style.left = x + "px";
    tip.style.top = y + "px";
  }

  function markHot(el) {
    clearHot();
    const sel = `[data-radar-chart="${el.dataset.radarChart}"][data-radar-index="${el.dataset.radarIndex}"]`;
    document.querySelectorAll(sel).forEach((node) => {
      node.classList.add("is-hot");
      hot.push(node);
    });
  }

  document.addEventListener("pointerover", (event) => {
    const el = event.target.closest("[data-radar-tip]");
    if (!el) return;
    fillTip(el);
    placeTip(event.clientX, event.clientY);
    markHot(el);
  });

  document.addEventListener("pointermove", (event) => {
    if (tip.hidden) return;
    const el = event.target.closest("[data-radar-tip]");
    if (!el) return;
    placeTip(event.clientX, event.clientY);
  });

  document.addEventListener("pointerout", (event) => {
    const el = event.target.closest("[data-radar-tip]");
    if (!el) return;
    const next = event.relatedTarget && event.relatedTarget.closest
      ? event.relatedTarget.closest("[data-radar-tip]")
      : null;
    if (next) return;
    tip.hidden = true;
    clearHot();
  });

  document.addEventListener("click", (event) => {
    const link = event.target.closest(".aa-session-link");
    if (link) {
      const row = link.closest(".aa-session-row");
      if (row) {
        document.querySelectorAll(".aa-session-row.is-selected").forEach((el) => {
          el.classList.remove("is-selected");
        });
        row.classList.add("is-selected");
      }
      return;
    }
    const btn = event.target.closest("#toggle-workflows");
    if (!btn) return;
    const more = document.getElementById("more-workflows");
    if (!more) return;
    const expanded = !more.hidden;
    more.hidden = expanded;
    const total = btn.dataset.total || "";
    btn.textContent = expanded ? "Show all " + total + " workflows" : "Show fewer";
    btn.setAttribute("aria-expanded", expanded ? "false" : "true");
  });

  const initialStatus = document.getElementById("behaviour-status");
  if (initialStatus && initialStatus.hasAttribute("data-poll")) {
    const timer = setInterval(async () => {
      const curStatus = document.getElementById("behaviour-status");
      if (!curStatus || !curStatus.hasAttribute("data-poll")) {
        clearInterval(timer);
        return;
      }
      try {
        const res = await fetch(window.location.pathname + window.location.search, { headers: { "X-Requested-With": "poll" } });
        if (!res.ok) return;
        const doc = new DOMParser().parseFromString(await res.text(), "text/html");
        const nextStatus = doc.getElementById("behaviour-status");
        const nextContent = doc.getElementById("behaviour-content");
        const curContent = document.getElementById("behaviour-content");
        // The person picker's counts change when a pass finishes.
        const nextSide = doc.getElementById("beh-side");
        const curSide = document.getElementById("beh-side");
        if (nextSide && curSide && curSide.isConnected) curSide.replaceWith(nextSide);
        if (nextStatus && curStatus.isConnected) curStatus.replaceWith(nextStatus);
        if (nextContent && curContent && curContent.isConnected) curContent.replaceWith(nextContent);
        if (!nextStatus || !nextStatus.hasAttribute("data-poll")) {
          clearInterval(timer);
        }
      } catch {
        // ignore transient poll errors
      }
    }, 3000);
  }
})();
