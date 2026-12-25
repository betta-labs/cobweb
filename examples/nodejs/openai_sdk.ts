import OpenAI from 'openai';

// Connect to Cobweb Gateway endpoint
const client = new OpenAI({
  baseURL: process.env.COBWEB_GATEWAY_URL || 'http://localhost:8080/v1',
  apiKey: process.env.COBWEB_API_KEY || 'bg-sk-your-app-api-key',
});

async function main() {
  console.log('=== Cobweb Node.js Non-Streaming Completion ===');
  const completion = await client.chat.completions.create({
    model: 'gpt-4o',
    messages: [{ role: 'user', content: 'Say hello from TypeScript via Cobweb!' }],
  });
  console.log('Response:', completion.choices[0].message.content);

  console.log('\n=== Cobweb Node.js Streaming Completion ===');
  const stream = await client.chat.completions.create({
    model: 'qwen-max',
    messages: [{ role: 'user', content: 'Count from 1 to 5 with a short description for each number.' }],
    stream: true,
  });

  for await (const chunk of stream) {
    const content = chunk.choices[0]?.delta?.content || '';
    process.stdout.write(content);
  }
  console.log('\n');
}

main().catch(console.error);
