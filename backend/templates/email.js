(function () {
  // The page is rendered on the server, in no viewer's timezone: show the
  // viewer's own.
  document.querySelectorAll("time.email-date").forEach(function (el) {
    var at = new Date(el.getAttribute("datetime"));
    if (!isNaN(at)) el.textContent = at.toLocaleString();
  });

  var frame = document.querySelector(".email-frame");
  if (!frame) return;

  // The frame's document is same-origin but script-free, so it reports its
  // own height and the frame grows to fit it instead of scrolling inside. A
  // message laid out to a fixed width wider than the frame shrinks to fit,
  // the way a mail client shows it on a phone.
  function fit() {
    var doc;
    try {
      doc = frame.contentDocument;
    } catch (e) {
      return;
    }
    if (!doc || !doc.documentElement) return;
    var html = doc.documentElement;
    html.style.zoom = "1";
    var natural = Math.max(
      html.scrollWidth,
      doc.body ? doc.body.scrollWidth : 0
    );
    if (natural > frame.clientWidth) {
      html.style.zoom = String(frame.clientWidth / natural);
    }
    var height = Math.round(html.getBoundingClientRect().height);
    if (height > 0) frame.style.height = height + "px";
  }

  frame.addEventListener("load", function () {
    fit();
    try {
      new ResizeObserver(fit).observe(frame.contentDocument.documentElement);
    } catch (e) {
      /* no observer: the frame keeps the height measured on load */
    }
  });
  window.addEventListener("resize", fit);
})();
