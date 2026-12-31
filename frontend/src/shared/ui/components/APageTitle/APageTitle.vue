<template>
  <!-- The title of a page: one size everywhere, and a long name breaks instead of widening it. -->
  <h1 class="a-page-title a-text-h1"><slot /></h1>
</template>

<style scoped>
.a-page-title {
  min-width: 0;
  overflow-wrap: anywhere;
}
</style>
