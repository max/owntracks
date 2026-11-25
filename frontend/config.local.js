// Keep device markers visible without requesting external map tiles.
window.owntracks = window.owntracks || {};
window.owntracks.config = {
  map: {
    attribution: "",
    url: "data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='256' height='256'/%3E",
  },
};
