FROM maven:3.9.16-eclipse-temurin-21 AS build
WORKDIR /app
COPY pom.xml ./
RUN mvn -B -q dependency:go-offline
COPY src src
RUN mvn -B -q package -DskipTests

FROM eclipse-temurin:21.0.13.1_2-jre-noble
COPY --from=build /app/target/orders.jar /app.jar
CMD ["java", "-jar", "/app.jar"]
