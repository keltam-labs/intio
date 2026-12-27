# Documentación de Intio

Astro y Starlight en español. Usa Node 24 y, desde `site/`, ejecuta `npm ci` y `npm run dev`. Abre la ruta `/intio/` del servidor local.

Edita las páginas en `src/content/docs/` y el menú en `tools/routes.mjs`. El inicio rápido importa `../examples/primera-factura/main.go`. Comprueba su salida con `go run ../examples/primera-factura | diff -u src/salida.txt -`.

`npm run build` valida enlaces y genera el sitio, las páginas Markdown y `llms.txt` en `dist/`. Usa `npm run preview` para revisar ambos temas y el recorrido con teclado.

Pages construye en cada pull request. Desde `main` publica solo `intio/` en `keltam-labs/docs` con `DOCS_DEPLOY_KEY`.
