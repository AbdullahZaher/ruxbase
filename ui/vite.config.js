import fs from "node:fs";
import path from "node:path";
import { defineConfig } from "vite";

function resolveUiVersion() {
    const explicit = process.env.PB_VERSION?.trim();
    if (explicit) {
        return explicit;
    }

    const manifestPath = path.resolve(import.meta.dirname, "../upstream/pocketbase.json");
    const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
    const display = (manifest.ruxbase_display_version || "").trim();
    if (!display) {
        throw new Error("upstream/pocketbase.json is missing ruxbase_display_version");
    }
    if (
        manifest.release_qualification_status === "published" &&
        manifest.published_ruxbase_version === display
    ) {
        return display;
    }
    return display.endsWith("-dev") ? display : `${display}-dev`;
}

export default defineConfig({
    envPrefix: "PB",
    base: "./",
    define: {
        "import.meta.env.PB_VERSION": JSON.stringify(resolveUiVersion()),
    },
    build: {
        chunkSizeWarningLimit: 1000,
        reportCompressedSize: false,
    },
    resolve: {
        alias: {
            "@": import.meta.dirname + "/src",
        },
    },
});
