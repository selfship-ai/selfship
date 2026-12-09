(function () {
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
