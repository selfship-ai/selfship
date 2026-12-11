(() => {
  if (window.__selfshipBehaviourWired) return;
  window.__selfshipBehaviourWired = true;

  document.addEventListener("click", (event) => {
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
        const res = await fetch("/behaviour", { headers: { "X-Requested-With": "poll" } });
        if (!res.ok) return;
        const doc = new DOMParser().parseFromString(await res.text(), "text/html");
        const nextStatus = doc.getElementById("behaviour-status");
        const nextContent = doc.getElementById("behaviour-content");
        const curContent = document.getElementById("behaviour-content");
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
