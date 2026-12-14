<script setup lang="ts">
import { computed } from 'vue'
import FilingReviewCitation from './FilingReviewCitation.vue'
import { auditConclusionLabels } from '../lib/filingReviewExport'
import { filingRuleCheckLabels } from '../lib/domain'
import { filingTopologyInventory, groupFilingTopologyInventory } from '../lib/filingReviewEvidence'
import FilingReviewTopologyInventory from './FilingReviewTopologyInventory.vue'
import type { FilingRuleEvidence, FilingAuditConclusion } from '../lib/domain'
import type { AuditResponse } from '../lib/auditResponse'
const props = defineProps<{ result: AuditResponse; reviewable?: boolean }>()
const emit = defineEmits<{ locate: [source: FilingRuleEvidence]; review: [item: FilingAuditConclusion] }>()
const topology = computed(() => groupFilingTopologyInventory(filingTopologyInventory(
  props.result.checks.flatMap(check => check.topologyComparisons ?? []))))
const titles = computed(() => new Map(props.result.coverage.ruleExecutions?.map(rule => [rule.ruleId, rule.title])))
const groups = computed(() => (['defect', 'conflict', 'pending', 'attention'] as const).map(kind => ({
  kind, items: (props.result.coverage.conclusions ?? []).filter(item => item.conclusion === kind),
})).filter(group => group.items.length))
</script>
<template>
  <section class="audit-result" aria-label="备案审核结论">
    <p v-if="result.mode !== 'model'" role="status">{{ result.mode === 'local' ? '仅执行本地核验' : '模型核验未完整完成，请复核覆盖范围' }}</p>
    <p v-if="result.coverage.status !== 'complete'">覆盖不完整，请核实未覆盖项。</p>
    <p v-if="!groups.length">暂无问题条目，请结合核验覆盖情况判断。</p>
    <section v-for="group in groups" :key="group.kind" :class="group.kind">
      <h3>{{ auditConclusionLabels[group.kind] }} · {{ group.items.length }}</h3>
      <article v-for="item in group.items" :key="item.id">
        <strong>{{ item.title }}</strong>
        <p>{{ item.reason }}</p>
        <div class="references">
          <FilingReviewCitation v-for="(ref, index) in item.evidence" :key="index" :evidence="ref" compact @select="$emit('locate', $event)" />
          <slot name="actions" :item="item">
            <button v-if="reviewable" type="button" @click="emit('review', item)">复核</button>
          </slot>
        </div>
      </article>
    </section>
    <FilingReviewTopologyInventory v-if="topology.length" :groups="topology"
      :can-locate="ref => !!ref.attachmentId" :paragraph="ref => ref.location"
      :selected="() => false" :unavailable="false" @select="emit('locate', $event)" />
    <details v-if="result.checks.length">
      <summary>逐项核验记录（{{ result.checks.length }} 项）</summary>
      <p v-for="check in result.checks" :key="check.ruleId">
        {{ titles.get(check.ruleId) || check.ruleId }} · {{ filingRuleCheckLabels[check.status] }} · {{ check.message }}
      </p>
    </details>
  </section>
</template>
<style scoped>
.audit-result { color: #22344a; font-size: 14px; overflow-wrap: anywhere; }
article { padding: 8px 12px; margin: 6px 0; border: 1px solid #d9e4f2; border-left: 3px solid #ca860c; border-radius: 6px; }
.defect article, .conflict article { background: #fff9f9; border-left-color: #c82f36; }
p { margin: 4px 0; line-height: 1.6; }
.references { display: flex; flex-wrap: wrap; gap: 5px; align-items: center; }
button { margin-left: auto; background: transparent; border: none; color: #2459ac; cursor: pointer; }
</style>
