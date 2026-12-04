<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { sdkAdminApi, apiErrorMessage } from '../api/http'
interface Definition { scope: 'game'|'server'; code:string; name:string; enabled:boolean }
interface Policy { enabled:boolean; mode:'all'|'selected'; eventTypes:string[] }
const props=defineProps<{modelValue:string;readonly?:boolean}>()
const emit=defineEmits<{'update:modelValue':[value:string]}>()
const definitions=ref<Definition[]>([])
const error=ref('')
const loading=ref(false)
const policy=computed<Policy>(()=>{try {
 const p=JSON.parse(props.modelValue) as Partial<Policy>
 return {enabled:p.enabled===true,mode:p.mode==='all'?'all':'selected',eventTypes:Array.isArray(p.eventTypes)?p.eventTypes:[]}
}catch{return {enabled:false,mode:'selected',eventTypes:[]}}})
function change(patch:Partial<Policy>){emit('update:modelValue',JSON.stringify({...policy.value,...patch},null,2))}
const groups=computed(()=>[{title:'游戏事件',items:definitions.value.filter(d=>d.scope==='game')},{title:'区服事件',items:definitions.value.filter(d=>d.scope==='server')}])
const unavailable=computed(()=>policy.value.eventTypes.filter(code=>!definitions.value.some(d=>d.code===code)))
onMounted(async()=>{loading.value=true;try{
 const response=await sdkAdminApi.get<{definitions:Definition[]}>('/admin/event-catalog')
 definitions.value=(response.data.definitions??[]).filter(d=>d.enabled)
}catch(e){error.value=apiErrorMessage(e,'读取事件定义失败')}finally{loading.value=false}})
</script>
<template>
 <div v-loading="loading" style="width:100%">
  <el-switch :model-value="policy.enabled" :disabled="readonly" active-text="开启保存" inactive-text="关闭保存" @change="(value: string | number | boolean)=>change({enabled:value===true})"/>
  <template v-if="policy.enabled">
   <div style="margin:8px 0">
    <el-radio-group :model-value="policy.mode" :disabled="readonly" @change="(value: string | number | boolean)=>change({mode:value==='all'?'all':'selected'})">
     <el-radio-button value="all">全部事件</el-radio-button>
     <el-radio-button value="selected">指定事件</el-radio-button>
    </el-radio-group>
   </div>
   <el-alert v-if="error" :title="error" type="warning" :closable="false"/>
   <el-select v-if="policy.mode==='selected'" :model-value="policy.eventTypes" multiple filterable clearable :disabled="readonly || !!error" placeholder="选择需要保存的事件" style="width:100%" @update:model-value="(value: string[])=>change({eventTypes:value})">
    <el-option-group v-for="group in groups" :key="group.title" :label="group.title">
     <el-option v-for="d in group.items" :key="d.scope+'/'+d.code" :label="d.name+' ('+d.code+')'" :value="d.code"/>
    </el-option-group>
    <el-option-group v-if="unavailable.length" label="已停用或移除的事件">
     <el-option v-for="code in unavailable" :key="code" :label="code" :value="code"/>
    </el-option-group>
   </el-select>
   <div class="muted">{{ policy.mode==='all'?'新增事件自动保存':'仅保存选中事件；未选择则不保存' }}</div>
  </template>
  <div class="muted">区服事件按关联渠道包分别归档。</div>
 </div>
</template>
