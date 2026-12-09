// While an analysis is queued or running, refresh its status line every
// 10 seconds. When it ends, swap in the finished status and skill lists.
(function () {
  const status = document.getElementById("skill-status");
  if (!status || !status.hasAttribute("data-poll")) return;
  const timer = setInterval(async () => {
    if (!status.isConnected) {
      clearInterval(timer);
      return;
    }
    try {
      const res = await fetch("/skills", { headers: { Accept: "text/html" } });
      if (!res.ok) return;
      const doc = new DOMParser().parseFromString(await res.text(), "text/html");
      const next = doc.getElementById("skill-status");
      if (!next) return;
      if (next.hasAttribute("data-poll")) {
        status.innerHTML = next.innerHTML;
        return;
      }
      clearInterval(timer);
      status.replaceWith(next);
      const lists = doc.getElementById("skill-lists");
      const current = document.getElementById("skill-lists");
      if (lists && current) current.replaceWith(lists);
    } catch {
      // Try again on the next tick.
    }
  }, 10000);
})();
