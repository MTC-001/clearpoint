package com.clearpoint.indexer.rpc;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.springframework.stereotype.Component;

import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;

@Component
public class CometRpcClient {
    private final ObjectMapper objectMapper;
    private final HttpClient httpClient;

    public CometRpcClient(ObjectMapper objectMapper) {
        this.objectMapper = objectMapper;
        this.httpClient = HttpClient.newBuilder()
                .connectTimeout(Duration.ofSeconds(3))
                .version(HttpClient.Version.HTTP_1_1)
                .build();
    }

    private JsonNode getJson(String url) {
        HttpRequest req = HttpRequest.newBuilder(URI.create(url))
                .timeout(Duration.ofSeconds(10))
                .GET()
                .build();
        try {
            HttpResponse<String> resp = httpClient.send(req, HttpResponse.BodyHandlers.ofString());
            if (resp.statusCode() != 200) {
                throw new RuntimeException("CometBFT RPC HTTP " + resp.statusCode() + " for " + url);
            }
            JsonNode root = objectMapper.readTree(resp.body());
            JsonNode result = root.get("result");
            if (result == null || result.isNull()) {
                throw new RuntimeException("CometBFT RPC missing result for " + url + ": " + resp.body());
            }
            return result;
        } catch (IOException e) {
            throw new RuntimeException("RPC IO error for " + url + ": " + e.getMessage(), e);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new RuntimeException("RPC interrupted for " + url, e);
        }
    }

    public JsonNode status(String rpcUrl) {
        return getJson(stripSlash(rpcUrl) + "/status");
    }

    public JsonNode blockResults(String rpcUrl, long height) {
        return getJson(stripSlash(rpcUrl) + "/block_results?height=" + height);
    }

    public JsonNode block(String rpcUrl, long height) {
        return getJson(stripSlash(rpcUrl) + "/block?height=" + height);
    }

    private String stripSlash(String s) {
        return s.endsWith("/") ? s.substring(0, s.length() - 1) : s;
    }
}
