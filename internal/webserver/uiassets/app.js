(function () {
  if (!document.documentElement.dataset.copyBound) {
    document.documentElement.dataset.copyBound = "1";
    document.addEventListener("click", async (event) => {
      const btn = event.target.closest("[data-copy]");
      if (!btn) return;
      const el = document.getElementById(btn.getAttribute("data-copy"));
      if (!el) return;
      const label = btn.textContent;
      try {
        await navigator.clipboard.writeText(el.textContent);
        btn.textContent = "Copied";
      } catch (e) {
        btn.textContent = "Copy failed";
      }
      setTimeout(() => {
        btn.textContent = label;
      }, 1500);
    });
  }

  const toggle = document.getElementById("nav-toggle");
  if (toggle) {
    document.querySelectorAll(".app-frame a[href]").forEach((link) => {
      link.addEventListener("click", () => {
        if (window.matchMedia("(max-width: 767px)").matches) {
          toggle.checked = false;
        }
      });
    });
  }

  const nav = document.querySelector(".settings-nav");
  if (!nav || !("IntersectionObserver" in window)) return;

  const links = [...nav.querySelectorAll(".settings-nav-link")];
  const sections = links
    .map((link) => {
      const id = link.getAttribute("href")?.slice(1);
      return id ? document.getElementById(id) : null;
    })
    .filter(Boolean);

  if (sections.length === 0) return;

  const setActive = (id) => {
    links.forEach((link) => {
      const on = link.getAttribute("href") === "#" + id;
      link.classList.toggle("is-active", on);
    });
  };

  const observer = new IntersectionObserver(
    (entries) => {
      const visible = entries
        .filter((e) => e.isIntersecting)
        .sort((a, b) => b.intersectionRatio - a.intersectionRatio);
      if (visible[0]?.target?.id) setActive(visible[0].target.id);
    },
    { rootMargin: "-20% 0px -55% 0px", threshold: [0.1, 0.35, 0.6] },
  );

  sections.forEach((section) => observer.observe(section));
  setActive(sections[0].id);
})();

// Show every <time datetime> in the browser's time zone and name that zone.
// The server renders times in its own zone, which for a boot service may not
// be the person's. Content swapped in later (htmx, polling) is handled by the
// observer.
(function () {
  const root = document.documentElement;
  if (root.dataset.localTimeBound) {
    localize(document);
    return;
  }
  root.dataset.localTimeBound = "1";

  function zoneAbbr(date) {
    try {
      const part = new Intl.DateTimeFormat(undefined, { timeZoneName: "short" })
        .formatToParts(date)
        .find((p) => p.type === "timeZoneName");
      return part ? part.value : "";
    } catch {
      return "";
    }
  }

  function zoneName() {
    try {
      return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
    } catch {
      return "";
    }
  }

  function zoneLabel() {
    const name = zoneName();
    const abbr = zoneAbbr(new Date());
    if (name && abbr && abbr !== name) return name + " (" + abbr + ")";
    return name || abbr;
  }

  // Only an ISO time with a zone: a bare "2026-01-02 15:04" would be read
  // as browser-local and shift by the zone offset.
  function parse(raw) {
    if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:\d{2})$/.test(raw || "")) return null;
    const d = new Date(raw);
    return isNaN(d.getTime()) ? null : d;
  }

  function format(d, style) {
    const now = new Date();
    const time = { hour: "2-digit", minute: "2-digit" };
    if (style === "clock" && d.toDateString() === now.toDateString()) {
      return d.toLocaleTimeString(undefined, time);
    }
    const opts = { month: "short", day: "numeric", ...time };
    if (style === "full" || d.getFullYear() !== now.getFullYear()) opts.year = "numeric";
    if (style === "full") opts.second = "2-digit";
    return d.toLocaleString(undefined, opts);
  }

  function title(d) {
    const name = zoneName();
    const text = d.toLocaleString(undefined, { dateStyle: "full", timeStyle: "long" });
    return name ? text + " (" + name + ")" : text;
  }

  function each(scope, selector, fn) {
    if (scope.nodeType !== 1 && scope.nodeType !== 9) return;
    if (scope.nodeType === 1 && scope.matches(selector)) fn(scope);
    scope.querySelectorAll(selector).forEach(fn);
  }

  function localize(scope) {
    each(scope, "time[datetime]:not([data-localized])", (el) => {
      const d = parse(el.getAttribute("datetime"));
      if (!d) return;
      el.dataset.localized = "1";
      el.textContent = format(d, el.dataset.timeStyle || "");
      el.title = title(d);
    });
    each(scope, "[data-local-label]:not([data-localized])", (el) => {
      const raw = el.getAttribute("data-local-label");
      if (!raw) return;
      el.dataset.localized = "1";
      el.textContent = raw.replace(/\{([^{}]+)\}/g, (m, at) => {
        const d = parse(at);
        return d ? format(d, "") : m;
      });
    });
    const label = zoneLabel();
    each(scope, "[data-tz-name]", (el) => {
      el.textContent = label;
    });
    each(scope, "[data-tz-note]", (el) => {
      el.hidden = !label;
    });
    const abbr = zoneAbbr(new Date());
    each(scope, "[data-tz-abbr]", (el) => {
      el.textContent = abbr ? "(" + abbr + ")" : "";
    });
  }

  localize(document);
  if ("MutationObserver" in window) {
    new MutationObserver((records) => {
      records.forEach((r) => r.addedNodes.forEach((n) => localize(n)));
    }).observe(root, { childList: true, subtree: true });
  }
})();
