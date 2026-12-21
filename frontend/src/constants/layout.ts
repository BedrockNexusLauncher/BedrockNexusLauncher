export const LAYOUT = {
  PAGE: {
    CONTAINER:
      "w-full max-w-full mx-auto px-4 pb-4 pt-[var(--content-pt)] h-full flex flex-col gap-4 overflow-y-auto overflow-x-hidden",
    ANIMATION: {
      initial: { opacity: 0, y: 10 },
      animate: { opacity: 1, y: 0 },
      // Shared "enter" curve — matches --ease-enter / --dur-base in style.css
      transition: { duration: 0.3, ease: [0.22, 1, 0.36, 1] },
    },
  },
  /** List pages whose header/search card stays fixed while only the list scrolls. */
  LIST_PAGE: {
    PAGE: "min-h-0 !overflow-hidden",
    HEADER: "shrink-0 sticky top-[var(--content-pt)] z-20 backdrop-blur-xl",
    SCROLL:
      "min-h-0 flex-1 overflow-y-auto overflow-x-hidden custom-scrollbar flex flex-col gap-4 p-1",
    FOOTER: "flex shrink-0 justify-center",
  },
  GLASS_CARD: {
    BASE: "material-panel border border-black/5 dark:border-white/10 shadow-sm bg-white/50 dark:bg-zinc-950/50 rounded-4xl",
    HEADER: "p-6 block border-b border-default-200 dark:border-white/10",
    BODY: "flex flex-col gap-4 p-4",
  },
  CARD_HOVER: "card-hover",
  NAVBAR_BG: "material-panel bg-white/50 dark:bg-zinc-950/50 backdrop-blur-md",
};
