import { createApp } from 'vue'
import Root from './Root.vue'
import type { Result } from './result'
import './style.css'

const data = document.getElementById('result')?.textContent
if (data) createApp(Root, { result: JSON.parse(data) as Result | null }).mount('#app')
