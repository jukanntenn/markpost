(function () {
  // The page is rendered on the server, in no viewer's timezone: show the
  // viewer's own, shortly, and spell it out in full on hover.
  document.querySelectorAll("time.email-date").forEach(function (el) {
    var at = new Date(el.getAttribute("datetime"));
    if (isNaN(at)) return;
    var date = at.toLocaleDateString(undefined, {
      year: "numeric",
      month: "short",
      day: "numeric",
    });
    var time = at.toLocaleTimeString(undefined, {
      hour: "numeric",
      minute: "2-digit",
    });
    el.title = at.toLocaleString(undefined, {
      dateStyle: "full",
      timeStyle: "long",
    });
    el.textContent = date + ", " + time;
  });

  var frame = document.querySelector(".email-frame");
  if (!frame) return;

  // The frame's document is same-origin but script-free, so it reports its
  // own height and the frame grows to fit it: the message lies open down the
  // page, and nothing scrolls inside the frame. A message laid out to a fixed
  // width wider than the frame shrinks to fit, the way a mail client shows it
  // on a phone.
  var doc;
  function fit() {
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
      doc.body ? doc.body.scrollWidth : 0,
    );
    if (natural > frame.clientWidth) {
      html.style.zoom = String(frame.clientWidth / natural);
    }
    var height = html.getBoundingClientRect().height;
    if (height > 0) frame.style.height = height + "px";
    // The page sizes the frame; the frame does not scroll. A frame snapped to
    // the device's pixels can come out a fraction short of its document, and
    // that fraction would draw a scrollbar.
    html.style.overflow = "hidden";
  }

  var observed;
  function takeOver() {
    try {
      doc = frame.contentDocument;
    } catch (e) {
      return;
    }
    // Until the frame's own document is in it, there is nothing to size.
    if (!doc || doc.URL !== "about:srcdoc") return;
    fit();
    if (observed === doc) return;
    observed = doc;
    try {
      new ResizeObserver(fit).observe(doc.documentElement);
    } catch (e) {
      /* no observer: the frame keeps the height measured on load */
    }
  }

  // This script is deferred, and a srcdoc document already in the page's
  // markup does not wait for it: either can come first. Whichever comes
  // second sizes the frame. A frame that loaded first would otherwise keep
  // the height its style sheet gives it, and scroll.
  frame.addEventListener("load", takeOver);
  takeOver();
  window.addEventListener("resize", fit);
})();
