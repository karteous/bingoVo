try {
  var theme = localStorage.getItem("theme");
  var dark = theme === "dark";
  var root = document.documentElement;
  root.classList.toggle("dark", dark);
  root.setAttribute("data-theme", dark ? "dark" : "light");
  // Pre-paint background to avoid a flash before the CSS bundle loads.
  // Applied via CSSOM so it is not blocked by the strict style-src CSP.
  root.style.background = dark ? "#101014" : "#f9fafb";
  var metas = document.querySelectorAll('meta[name="theme-color"]');
  for (var i = 0; i < metas.length; i++) {
    metas[i].setAttribute("content", dark ? "#101014" : "#f9fafb");
  }
} catch (e) {}
